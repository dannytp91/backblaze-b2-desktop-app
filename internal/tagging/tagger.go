package tagging

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// LargeFileThreshold marks files >= 100 MB with the "large-file" tag.
	LargeFileThreshold = 100 * 1024 * 1024
	// MaxExtractBytes caps Tier 2 text extraction to 256 KB per file.
	MaxExtractBytes = 256 * 1024
)

// Tagger produces deterministic tags for an object from its metadata.
type Tagger interface {
	Tag(objectKey, contentType string, sizeBytes int64) []string
}

// RuleTagger assigns zero-cost deterministic tags by format, top-level folder, year, and size.
type RuleTagger struct{}

func NewRuleTagger() *RuleTagger {
	return &RuleTagger{}
}

var yearPattern = regexp.MustCompile(`(?:^|[/_\-\s.])(20[0-9]{2})(?:$|[/_\-\s.])`)

var extTags = map[string]string{
	".pdf":  "pdf",
	".png":  "image",
	".jpg":  "image",
	".jpeg": "image",
	".gif":  "image",
	".webp": "image",
	".heic": "image",
	".svg":  "image",
	".mp4":  "video",
	".mov":  "video",
	".mkv":  "video",
	".webm": "video",
	".avi":  "video",
	".doc":  "document",
	".docx": "document",
	".txt":  "document",
	".md":   "document",
	".rtf":  "document",
	".csv":  "document",
	".xls":  "document",
	".xlsx": "document",
	".ppt":  "document",
	".pptx": "document",
	".zip":  "archive",
	".tar":  "archive",
	".gz":   "archive",
	".7z":   "archive",
	".go":   "code",
	".ts":   "code",
	".js":   "code",
	".py":   "code",
	".json": "code",
	".yaml": "code",
	".yml":  "code",
	".sql":  "code",
}

func (r *RuleTagger) Tag(objectKey, contentType string, sizeBytes int64) []string {
	set := make(map[string]struct{})
	add := func(t string) {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" {
			set[t] = struct{}{}
		}
	}

	ext := strings.ToLower(path.Ext(objectKey))
	if tag, ok := extTags[ext]; ok {
		add(tag)
	} else {
		mime := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
		switch {
		case mime == "application/pdf":
			add("pdf")
		case strings.HasPrefix(mime, "image/"):
			add("image")
		case strings.HasPrefix(mime, "video/"):
			add("video")
		case strings.HasPrefix(mime, "text/"),
			strings.HasPrefix(mime, "application/vnd.openxmlformats-"),
			mime == "application/msword":
			add("document")
		}
	}

	if slash := strings.Index(objectKey, "/"); slash > 0 {
		folder := strings.TrimSpace(objectKey[:slash])
		if folder != "" && len(folder) <= 40 {
			add("folder:" + folder)
		}
	}

	if m := yearPattern.FindStringSubmatch(objectKey); len(m) == 2 {
		add("year:" + m[1])
	}

	if sizeBytes >= LargeFileThreshold {
		add("large-file")
	}

	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

var textExtractExts = map[string]bool{
	".txt":  true,
	".md":   true,
	".csv":  true,
	".json": true,
	".log":  true,
	".yaml": true,
	".yml":  true,
	".xml":  true,
	".html": true,
	".go":   true,
	".ts":   true,
	".js":   true,
	".py":   true,
	".sql":  true,
}

// ExtractTextIfSmall reads up to maxBytes from localPath if it has a plain-text extension
// and valid UTF-8 content, enabling zero-egress Tier 2 indexing on upload/download.
func ExtractTextIfSmall(localPath string, maxBytes int64) string {
	if maxBytes <= 0 {
		maxBytes = MaxExtractBytes
	}
	ext := strings.ToLower(filepath.Ext(localPath))
	if !textExtractExts[ext] {
		return ""
	}
	f, err := os.Open(localPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	buf, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || len(buf) == 0 || !utf8.Valid(buf) {
		return ""
	}
	return strings.TrimSpace(string(buf))
}
