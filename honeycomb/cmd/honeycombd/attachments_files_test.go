package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/smile-minecraft/HoneyComb/honeycomb/pkg/client"
)

func namedDraft(name, hint string, data []byte) client.SessionAttachmentDraft {
	return client.SessionAttachmentDraft{
		Data: base64.StdEncoding.EncodeToString(data), Name: name, MIMEType: hint,
	}
}

func zipWith(t *testing.T, name, body string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	file, err := writer.Create(name)
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	if _, err := file.Write([]byte(body)); err != nil {
		t.Fatalf("zip write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buffer.Bytes()
}

func gzipOf(t *testing.T, body string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write([]byte(body)); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buffer.Bytes()
}

func bmpOf(width, height int) []byte {
	data := make([]byte, 54)
	data[0], data[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(data[14:18], 40)
	binary.LittleEndian.PutUint32(data[18:22], uint32(int32(width)))
	binary.LittleEndian.PutUint32(data[22:26], uint32(int32(height)))
	return data
}

// TestAcceptedFilesAreStoredFromTheirBytes pins the formats a message may
// carry, and that the detected type comes from the bytes rather than the hint.
func TestAcceptedFilesAreStoredFromTheirBytes(t *testing.T) {
	svg := []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"></svg>`)
	cases := []struct {
		name  string
		draft client.SessionAttachmentDraft
		mime  string
	}{
		{name: "markdown", draft: namedDraft("notes.md", "", []byte("# notes\n")), mime: "text/markdown"},
		{name: "go", draft: namedDraft("main.go", "", []byte("package main\n")), mime: "text/x-go"},
		{name: "json", draft: namedDraft("data.json", "", []byte(`{"a":1}`)), mime: "application/json"},
		{name: "json unnamed", draft: namedDraft("", "", []byte(`{"a":1}`)), mime: "application/json"},
		{name: "yaml", draft: namedDraft("config.yaml", "", []byte("key: value\n")), mime: "text/yaml"},
		{name: "toml", draft: namedDraft("config.toml", "", []byte("name = \"x\"\n")), mime: "application/toml"},
		{name: "xml", draft: namedDraft("feed.xml", "", []byte("<feed></feed>\n")), mime: "application/xml"},
		{name: "csv", draft: namedDraft("rows.csv", "", []byte("a,b\n1,2\n")), mime: "text/csv"},
		{name: "tsv", draft: namedDraft("rows.tsv", "", []byte("a\tb\n")), mime: "text/tab-separated-values"},
		{name: "text", draft: namedDraft("plain.txt", "", []byte("hello\n")), mime: "text/plain"},
		{name: "log", draft: namedDraft("app.log", "", []byte("started\n")), mime: "text/plain"},
		{name: "sql", draft: namedDraft("query.sql", "", []byte("select 1;\n")), mime: "application/sql"},
		{name: "html", draft: namedDraft("index.html", "", []byte("<!DOCTYPE html><html></html>\n")), mime: "text/html"},
		{name: "css", draft: namedDraft("site.css", "", []byte("body { color: black; }\n")), mime: "text/css"},
		{name: "csv hint", draft: namedDraft("", "text/csv", []byte("a,b\n")), mime: "text/csv"},
		{name: "svg", draft: namedDraft("diagram.svg", "", svg), mime: "image/svg+xml"},
		{name: "bmp", draft: namedDraft("pixel.bmp", "", bmpOf(2, 2)), mime: "image/bmp"},
		{name: "pdf", draft: namedDraft("report.pdf", "", []byte("%PDF-1.4\n")), mime: "application/pdf"},
		{name: "gzip", draft: namedDraft("notes.gz", "", gzipOf(t, "hello")), mime: "application/gzip"},
		{name: "docx", draft: namedDraft("report.docx", "", zipWith(t, "word/document.xml", "<w:document/>")), mime: mimeDOCX},
		{name: "xlsx", draft: namedDraft("sheet.xlsx", "", zipWith(t, "xl/workbook.xml", "<workbook/>")), mime: mimeXLSX},
		{name: "pptx", draft: namedDraft("deck.pptx", "", zipWith(t, "ppt/presentation.xml", "<p:presentation/>")), mime: mimePPTX},
		{name: "zip", draft: namedDraft("bundle.zip", "", zipWith(t, "readme.txt", "hi")), mime: "application/zip"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, stored, err := decodeAttachment(testCase.draft)
			if err != nil {
				t.Fatalf("decodeAttachment() error = %v", err)
			}
			if stored.MIMEType != testCase.mime {
				t.Fatalf("MIMEType = %q, want %q", stored.MIMEType, testCase.mime)
			}
		})
	}
	if _, _, err := decodeAttachment(namedDraft("huge.bmp", "", bmpOf(20000, 20000))); err == nil {
		t.Fatal("decodeAttachment() accepted a bitmap over the pixel limit")
	}
}

// TestAFileRoundTripsThroughTheDaemon pins that a named text file is stored,
// named, and read back as the bytes that were sent.
func TestAFileRoundTripsThroughTheDaemon(t *testing.T) {
	started := startTestDaemon(t, nil)
	session := newSession(t, started.client, "")
	sent := []byte("# notes\n")
	var message client.SessionMessage
	call(t, started, client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{namedDraft("notes.md", "text/plain", sent)},
	}, &message)
	if len(message.Attachments) != 1 || message.Attachments[0].Name != "notes.md" || message.Attachments[0].MIMEType != "text/markdown" {
		t.Fatalf("stored = %+v, want notes.md as markdown", message.Attachments)
	}
	var got client.SessionAttachmentData
	call(t, started, client.MethodSessionAttachment, map[string]string{
		"sessionId": session.ID, "attachmentId": message.Attachments[0].ID,
	}, &got)
	raw, err := base64.StdEncoding.DecodeString(got.Data)
	if err != nil || !bytes.Equal(raw, sent) {
		t.Fatalf("read back %q (err %v), want the bytes that were sent", raw, err)
	}
}

// TestASymlinkIsNeverTheStoredAttachment pins that a link planted where an
// attachment will be stored is replaced, and that a link put there afterwards
// is not followed when the file is read.
func TestASymlinkIsNeverTheStoredAttachment(t *testing.T) {
	started := startTestDaemon(t, nil)
	session := newSession(t, started.client, "")
	payload := []byte("# notes\n")
	id := attachmentID(payload)
	path, err := started.daemon.attachmentPath(session.ID, id)
	if err != nil {
		t.Fatalf("attachmentPath() error = %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	var message client.SessionMessage
	call(t, started, client.MethodSessionSend, client.SessionSend{
		SessionID: session.ID, Role: client.SessionRoleUser, Text: "look",
		Attachments: []client.SessionAttachmentDraft{namedDraft("notes.md", "", payload)},
	}, &message)
	got, err := os.ReadFile(outside)
	if err != nil || string(got) != "secret" {
		t.Fatalf("the file outside the attachment folder = %q (err %v), want it untouched", got, err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		t.Fatalf("the stored attachment is not a regular file: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}
	if _, err := started.client.Call(testContext(t), client.MethodSessionAttachment, map[string]string{
		"sessionId": session.ID, "attachmentId": message.Attachments[0].ID,
	}); err == nil {
		t.Fatal("session.attachment followed a symlink")
	}
	got, err = os.ReadFile(outside)
	if err != nil || string(got) != "secret" {
		t.Fatalf("reading the attachment changed the link target to %q (err %v)", got, err)
	}
}
