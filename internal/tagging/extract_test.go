package tagging

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"strings"
	"testing"
)

func TestIsDeepIndexable(t *testing.T) {
	if !IsDeepIndexable("docs/report.docx") || !IsDeepIndexable("docs/invoice.PDF") || !IsDeepIndexable("photos/IMG_001.JPG") || !IsDeepIndexable("notes.md") {
		t.Fatal("expected docx, pdf, jpg, and md to be deep-indexable")
	}
	if IsDeepIndexable("video.mp4") || IsDeepIndexable("archive.zip") || IsDeepIndexable("binary.bin") {
		t.Fatal("expected mp4, zip, and bin to be skipped")
	}
}

func TestExtractContentFromBytes_DOCX(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
  <w:body>
    <w:p><w:r><w:t>Quarterly Tax Summary</w:t></w:r></w:p>
    <w:p><w:r><w:t>Backblaze B2 Storage</w:t></w:r></w:p>
  </w:body>
</w:document>`))
	_ = zw.Close()

	got := ExtractContentFromBytes("finance/q1.docx", buf.Bytes(), MaxExtractBytes)
	if !strings.Contains(got, "Quarterly Tax Summary") || !strings.Contains(got, "Backblaze B2 Storage") {
		t.Fatalf("unexpected docx text: %q", got)
	}
}

func TestExtractContentFromBytes_PDF_FlateAndRaw(t *testing.T) {
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write([]byte("BT /F1 12 Tf (Invoice 2026-042) Tj (Total \\$199) Tj ET"))
	_ = zw.Close()

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode >>\nstream\n")
	pdf.Write(compressed.Bytes())
	pdf.WriteString("\nendstream\nendobj\n%%EOF")

	got := ExtractContentFromBytes("billing/invoice.pdf", pdf.Bytes(), MaxExtractBytes)
	if !strings.Contains(got, "Invoice 2026-042") || !strings.Contains(got, "Total $199") {
		t.Fatalf("unexpected pdf text: %q", got)
	}
}

func TestExtractContentFromBytes_PDF_ToUnicodeCMap(t *testing.T) {
	// Stream 1: Flate-compressed ToUnicode CMap with beginbfchar + beginbfrange (scalar + array).
	cmapSrc := `/CIDInit /ProcSet findresource begin
12 dict begin
begincmap
2 beginbfchar
<0001> <0042>
<0002> <0032>
endbfchar
1 beginbfrange
<0010> <0012> <0061>
endbfrange
1 beginbfrange
<0020> <0021> [<004F> <004B>]
endbfrange
endcmap`
	var cmapCompressed bytes.Buffer
	zw1 := zlib.NewWriter(&cmapCompressed)
	_, _ = zw1.Write([]byte(cmapSrc))
	_ = zw1.Close()

	// Stream 2: Flate-compressed text block using hex glyph codes:
	// <00010002> -> "B2", <001000110012> -> "abc", <00200021> -> "OK"
	var contentCompressed bytes.Buffer
	zw2 := zlib.NewWriter(&contentCompressed)
	_, _ = zw2.Write([]byte("BT /F1 12 Tf <00010002> Tj [<001000110012> -10 <00200021>] TJ ET"))
	_ = zw2.Close()

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode >>\nstream\n")
	pdf.Write(cmapCompressed.Bytes())
	pdf.WriteString("\nendstream\nendobj\n2 0 obj\n<< /Filter /FlateDecode >>\nstream\n")
	pdf.Write(contentCompressed.Bytes())
	pdf.WriteString("\nendstream\nendobj\n%%EOF")

	got := ExtractContentFromBytes("reports/cmap.pdf", pdf.Bytes(), MaxExtractBytes)
	for _, want := range []string{"B2", "abc", "OK"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in CMap PDF output, got %q", want, got)
		}
	}
}

func TestExtractContentFromBytes_JPEGExif(t *testing.T) {
	// Build a minimal valid JPEG with an APP1 Little-Endian TIFF EXIF segment containing Make and Model.
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8)) // IFD0 offset

	// IFD0: 2 entries -> 2 + 2*12 + 4 = 30 bytes; values start at offset 8 + 30 = 38.
	makeVal := []byte("Fujifilm\x00")
	modelVal := []byte("X-T5\x00")
	makeOffset := uint32(38)
	modelOffset := uint32(38 + len(makeVal))

	_ = binary.Write(&tiff, binary.LittleEndian, uint16(2))
	// Entry 1: Make (0x010F), ASCII (2)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x010F))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(2))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(len(makeVal)))
	_ = binary.Write(&tiff, binary.LittleEndian, makeOffset)
	// Entry 2: Model (0x0110), ASCII (2)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0110))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(2))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(len(modelVal)))
	_ = binary.Write(&tiff, binary.LittleEndian, modelOffset)
	// Next IFD offset = 0
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))
	tiff.Write(makeVal)
	tiff.Write(modelVal)

	var jpeg bytes.Buffer
	jpeg.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
	app1Payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	_ = binary.Write(&jpeg, binary.BigEndian, uint16(len(app1Payload)+2))
	jpeg.Write(app1Payload)
	jpeg.Write([]byte{0xFF, 0xD9})

	got := ExtractContentFromBytes("photos/trip.jpg", jpeg.Bytes(), MaxExtractBytes)
	if !strings.Contains(got, "Make: Fujifilm") || !strings.Contains(got, "Model: X-T5") {
		t.Fatalf("unexpected jpeg exif text: %q", got)
	}
}

func TestExtractContentFromBytes_CorruptSafe(t *testing.T) {
	for _, name := range []string{"bad.docx", "bad.pdf", "bad.jpg", "bad.txt"} {
		_ = ExtractContentFromBytes(name, []byte{0xff, 0xfe, 0x00, 0x01}, 128)
	}
	if got := ExtractContentFromBytes("secret.pdf", []byte("%PDF-1.7\n<< /Encrypt 5 0 R >>\nBT (should not leak) Tj ET"), 128); got != "" {
		t.Fatalf("expected empty output for encrypted PDF, got %q", got)
	}
}
