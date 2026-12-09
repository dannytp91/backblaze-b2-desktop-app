package tagging

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// MaxDeepIndexFileSize caps single-file downloads during Tier 3 deep indexing (10 MB).
	MaxDeepIndexFileSize = 10 * 1024 * 1024
)

var richExtractExts = map[string]bool{
	".docx": true,
	".pdf":  true,
	".jpg":  true,
	".jpeg": true,
}

// IsDeepIndexable reports whether objectKey has an extension supported by Tier 2/3 content extraction.
func IsDeepIndexable(objectKey string) bool {
	ext := strings.ToLower(path.Ext(objectKey))
	return textExtractExts[ext] || richExtractExts[ext]
}

// ExtractContentFromFile extracts searchable text or metadata (plain text, DOCX, PDF, JPEG EXIF)
// from localPath, capped at maxBytes.
func ExtractContentFromFile(localPath string, maxBytes int64) string {
	if maxBytes <= 0 {
		maxBytes = MaxExtractBytes
	}
	ext := strings.ToLower(path.Ext(localPath))
	if !textExtractExts[ext] && !richExtractExts[ext] {
		return ""
	}
	f, err := os.Open(localPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	readCap := maxBytes
	if richExtractExts[ext] {
		readCap = MaxDeepIndexFileSize
	}
	data, err := io.ReadAll(io.LimitReader(f, readCap))
	if err != nil || len(data) == 0 {
		return ""
	}
	return ExtractContentFromBytes(localPath, data, maxBytes)
}

// ExtractContentFromBytes extracts searchable text or metadata from raw file bytes, capped at maxBytes.
func ExtractContentFromBytes(objectKey string, data []byte, maxBytes int64) string {
	if maxBytes <= 0 {
		maxBytes = MaxExtractBytes
	}
	if len(data) == 0 {
		return ""
	}
	ext := strings.ToLower(path.Ext(objectKey))
	var out string
	switch {
	case textExtractExts[ext]:
		if int64(len(data)) > maxBytes {
			data = data[:maxBytes]
		}
		if utf8.Valid(data) {
			out = string(data)
		}
	case ext == ".docx":
		out = extractDOCX(data, maxBytes)
	case ext == ".pdf":
		out = extractPDF(data, maxBytes)
	case ext == ".jpg" || ext == ".jpeg":
		out = extractJPEGExif(data)
	default:
		return ""
	}
	out = strings.TrimSpace(out)
	if int64(len(out)) > maxBytes {
		out = out[:maxBytes]
		for len(out) > 0 && !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}

func extractDOCX(data []byte, maxBytes int64) string {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return ""
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return ""
		}
		defer rc.Close()

		// Guard against zip bombs when reading XML.
		dec := xml.NewDecoder(io.LimitReader(rc, maxBytes*8))
		var sb strings.Builder
		inText := false
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "t" {
					inText = true
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "t":
					inText = false
				case "p", "tr", "br":
					if sb.Len() > 0 {
						sb.WriteByte('\n')
					}
				case "tab":
					sb.WriteByte(' ')
				}
			case xml.CharData:
				if inText {
					sb.Write(t)
					if int64(sb.Len()) >= maxBytes {
						return sb.String()
					}
				}
			}
		}
		return sb.String()
	}
	return ""
}

// extractPDF extracts text from uncompressed and FlateDecode PDF streams,
// supporting both literal (...) strings and ToUnicode CMap hex <...> strings.
// Encrypted PDFs (/Encrypt) return empty string without scanning ciphertext.
func extractPDF(data []byte, maxBytes int64) string {
	if bytes.Contains(data, []byte("/Encrypt")) {
		return ""
	}
	var streams [][]byte
	cmap := make(map[string]string)

	// Pass 1: collect inflated streams and parse any ToUnicode CMap tables.
	pos := 0
	for pos < len(data) {
		sIdx := bytes.Index(data[pos:], []byte("stream"))
		if sIdx < 0 {
			break
		}
		start := pos + sIdx + len("stream")
		if start < len(data) && data[start] == '\r' {
			start++
		}
		if start < len(data) && data[start] == '\n' {
			start++
		}
		eIdx := bytes.Index(data[start:], []byte("endstream"))
		if eIdx < 0 {
			break
		}
		raw := data[start : start+eIdx]
		pos = start + eIdx + len("endstream")

		chunk := raw
		if zr, err := zlib.NewReader(bytes.NewReader(bytes.TrimSpace(raw))); err == nil {
			if inflated, err := io.ReadAll(io.LimitReader(zr, maxBytes*4)); err == nil && len(inflated) > 0 {
				chunk = inflated
			}
			_ = zr.Close()
		}
		if bytes.Contains(chunk, []byte("beginbfchar")) || bytes.Contains(chunk, []byte("beginbfrange")) {
			parseToUnicodeCMap(chunk, cmap)
		}
		streams = append(streams, chunk)
	}

	var sb strings.Builder
	appendText := func(s string) bool {
		s = strings.TrimSpace(s)
		if s == "" {
			return false
		}
		if sb.Len() > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(s)
		return int64(sb.Len()) >= maxBytes
	}

	// Pass 2: extract literal (...) and hex <...> text inside BT ... ET blocks.
	for _, chunk := range streams {
		if extractPDFTextBlocks(chunk, cmap, appendText) {
			return sb.String()
		}
	}

	if sb.Len() == 0 {
		extractPDFTextBlocks(data, cmap, appendText)
	}
	return sb.String()
}

func parseToUnicodeCMap(buf []byte, cmap map[string]string) {
	text := string(buf)
	for _, section := range extractCMapSections(text, "beginbfchar", "endbfchar") {
		tokens := extractHexTokens(section)
		for i := 0; i+1 < len(tokens); i += 2 {
			if decoded := decodeUTF16BEHex(tokens[i+1]); decoded != "" {
				cmap[strings.ToUpper(tokens[i])] = decoded
			}
		}
	}
	for _, section := range extractCMapSections(text, "beginbfrange", "endbfrange") {
		parseBFRangeSection(section, cmap)
	}
}

func extractCMapSections(text, startTok, endTok string) []string {
	var out []string
	pos := 0
	for pos < len(text) {
		s := strings.Index(text[pos:], startTok)
		if s < 0 {
			break
		}
		begin := pos + s + len(startTok)
		e := strings.Index(text[begin:], endTok)
		if e < 0 {
			break
		}
		out = append(out, text[begin:begin+e])
		pos = begin + e + len(endTok)
	}
	return out
}

func extractHexTokens(s string) []string {
	var tokens []string
	for i := 0; i < len(s); i++ {
		if s[i] != '<' {
			continue
		}
		end := strings.IndexByte(s[i+1:], '>')
		if end < 0 {
			break
		}
		tok := strings.TrimSpace(s[i+1 : i+1+end])
		if tok != "" {
			tokens = append(tokens, tok)
		}
		i += end + 1
	}
	return tokens
}

func parseBFRangeSection(section string, cmap map[string]string) {
	i := 0
	nextHex := func() (string, bool) {
		for i < len(section) && section[i] != '<' {
			i++
		}
		if i >= len(section) {
			return "", false
		}
		end := strings.IndexByte(section[i+1:], '>')
		if end < 0 {
			i = len(section)
			return "", false
		}
		tok := strings.TrimSpace(section[i+1 : i+1+end])
		i += end + 2
		return tok, true
	}

	for i < len(section) {
		srcStartHex, ok := nextHex()
		if !ok {
			break
		}
		srcEndHex, ok := nextHex()
		if !ok {
			break
		}
		startVal, err1 := strconv.ParseUint(srcStartHex, 16, 32)
		endVal, err2 := strconv.ParseUint(srcEndHex, 16, 32)
		if err1 != nil || err2 != nil || endVal < startVal || endVal-startVal > 4096 {
			continue
		}
		width := len(srcStartHex)

		for i < len(section) && (section[i] == ' ' || section[i] == '\t' || section[i] == '\r' || section[i] == '\n') {
			i++
		}
		if i < len(section) && section[i] == '[' {
			closeIdx := strings.IndexByte(section[i+1:], ']')
			if closeIdx < 0 {
				break
			}
			arrTokens := extractHexTokens(section[i+1 : i+1+closeIdx])
			i += closeIdx + 2
			for idx, dstHex := range arrTokens {
				code := startVal + uint64(idx)
				if code > endVal {
					break
				}
				if decoded := decodeUTF16BEHex(dstHex); decoded != "" {
					cmap[fmt.Sprintf("%0*X", width, code)] = decoded
				}
			}
		} else {
			dstHex, ok := nextHex()
			if !ok {
				break
			}
			dstBase, err := strconv.ParseUint(dstHex, 16, 32)
			if err != nil {
				continue
			}
			for code := startVal; code <= endVal; code++ {
				r := rune(dstBase + (code - startVal))
				if utf8.ValidRune(r) {
					cmap[fmt.Sprintf("%0*X", width, code)] = string(r)
				}
			}
		}
	}
}

func decodeUTF16BEHex(h string) string {
	h = strings.ReplaceAll(h, " ", "")
	if len(h)%2 == 1 {
		h += "0"
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b) == 0 {
		return ""
	}
	if len(b) == 1 {
		if b[0] >= 0x20 && b[0] < 0x7f {
			return string(b)
		}
		return ""
	}
	u16 := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		u16 = append(u16, binary.BigEndian.Uint16(b[i:i+2]))
	}
	return string(utf16.Decode(u16))
}

func decodePDFHexString(hexStr string, cmap map[string]string) string {
	clean := strings.ToUpper(strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'F') || (r >= 'a' && r <= 'f') {
			return r
		}
		return -1
	}, hexStr))
	if len(clean) == 0 {
		return ""
	}
	if len(cmap) > 0 {
		var sb strings.Builder
		matched := false
		for i := 0; i < len(clean); {
			if i+4 <= len(clean) {
				if v, ok := cmap[clean[i:i+4]]; ok {
					sb.WriteString(v)
					matched = true
					i += 4
					continue
				}
			}
			if i+2 <= len(clean) {
				if v, ok := cmap[clean[i:i+2]]; ok {
					sb.WriteString(v)
					matched = true
					i += 2
					continue
				}
			}
			i += 2
		}
		if matched {
			return sb.String()
		}
	}
	if len(clean)%2 == 1 {
		clean += "0"
	}
	raw, err := hex.DecodeString(clean)
	if err != nil {
		return ""
	}
	var sb strings.Builder
	for _, b := range raw {
		if b >= 0x20 && b < 0x7f {
			sb.WriteByte(b)
		}
	}
	return sb.String()
}

func extractPDFTextBlocks(buf []byte, cmap map[string]string, emit func(string) bool) bool {
	// Only inspect BT ... ET text blocks so metadata/dictionary strings are skipped.
	pos := 0
	for pos < len(buf) {
		bt := bytes.Index(buf[pos:], []byte("BT"))
		if bt < 0 {
			break
		}
		blockStart := pos + bt + 2
		et := bytes.Index(buf[blockStart:], []byte("ET"))
		if et < 0 {
			break
		}
		block := buf[blockStart : blockStart+et]
		pos = blockStart + et + 2

		for i := 0; i < len(block); i++ {
			if block[i] == '(' {
				i++
				var word bytes.Buffer
				depth := 1
				for i < len(block) && depth > 0 {
					c := block[i]
					if c == '\\' && i+1 < len(block) {
						i++
						switch block[i] {
						case 'n':
							word.WriteByte('\n')
						case 'r':
							word.WriteByte('\r')
						case 't':
							word.WriteByte('\t')
						default:
							word.WriteByte(block[i])
						}
					} else if c == '(' {
						depth++
						word.WriteByte(c)
					} else if c == ')' {
						depth--
						if depth > 0 {
							word.WriteByte(c)
						}
					} else if c >= 0x20 && c < 0x7f {
						word.WriteByte(c)
					}
					i++
				}
				if word.Len() > 0 && emit(word.String()) {
					return true
				}
				continue
			}
			if block[i] == '<' && (i+1 >= len(block) || block[i+1] != '<') {
				end := bytes.IndexByte(block[i+1:], '>')
				if end < 0 {
					break
				}
				hexStr := string(block[i+1 : i+1+end])
				i += end + 1
				if decoded := decodePDFHexString(hexStr, cmap); decoded != "" && emit(decoded) {
					return true
				}
			}
		}
	}
	return false
}

// extractJPEGExif parses common ASCII EXIF tags (Make, Model, DateTime, Description, Artist, DateTimeOriginal)
// from a JPEG APP1 segment without external dependencies.
func extractJPEGExif(data []byte) string {
	if len(data) < 12 || data[0] != 0xFF || data[1] != 0xD8 {
		return ""
	}
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return ""
		}
		marker := data[i+1]
		if marker == 0xDA || marker == 0xD9 { // SOS or EOI
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(data) {
			break
		}
		if marker == 0xE1 && segLen > 8 && bytes.Equal(data[i+4:i+10], []byte("Exif\x00\x00")) {
			return parseTIFFExif(data[i+10 : i+2+segLen])
		}
		i += 2 + segLen
	}
	return ""
}

func parseTIFFExif(tiff []byte) string {
	if len(tiff) < 8 {
		return ""
	}
	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return ""
	}
	if bo.Uint16(tiff[2:4]) != 42 {
		return ""
	}
	ifd0Offset := int(bo.Uint32(tiff[4:8]))

	tagNames := map[uint16]string{
		0x010E: "Description",
		0x010F: "Make",
		0x0110: "Model",
		0x0132: "Date",
		0x013B: "Artist",
		0x9003: "DateTaken",
	}

	var parts []string
	var exifIFDOffset int
	readIFD := func(offset int) {
		if offset <= 0 || offset+2 > len(tiff) {
			return
		}
		count := int(bo.Uint16(tiff[offset : offset+2]))
		entryStart := offset + 2
		for n := 0; n < count; n++ {
			pos := entryStart + n*12
			if pos+12 > len(tiff) {
				break
			}
			tag := bo.Uint16(tiff[pos : pos+2])
			typ := bo.Uint16(tiff[pos+2 : pos+4])
			valCount := int(bo.Uint32(tiff[pos+4 : pos+8]))
			valOrOffset := bo.Uint32(tiff[pos+8 : pos+12])

			if tag == 0x8769 { // ExifIFDPointer
				exifIFDOffset = int(valOrOffset)
				continue
			}
			label, wanted := tagNames[tag]
			if !wanted || typ != 2 || valCount <= 0 || valCount > 1024 { // typ 2 == ASCII
				continue
			}
			var raw []byte
			if valCount <= 4 {
				raw = tiff[pos+8 : pos+8+valCount]
			} else {
				off := int(valOrOffset)
				if off < 0 || off+valCount > len(tiff) {
					continue
				}
				raw = tiff[off : off+valCount]
			}
			val := strings.TrimSpace(strings.TrimRight(string(raw), "\x00"))
			if val != "" && utf8.ValidString(val) {
				parts = append(parts, fmt.Sprintf("%s: %s", label, val))
			}
		}
	}

	readIFD(ifd0Offset)
	if exifIFDOffset > 0 {
		readIFD(exifIFDOffset)
	}
	return strings.Join(parts, " ")
}
