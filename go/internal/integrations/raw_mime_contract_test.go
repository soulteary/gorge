package integrations

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestRawMailDefaultsAndUnnamedAttachments(t *testing.T) {
	plain, err := ParseRaw(encodeMailFixture("Subject: fixture", "", "body without content type"))
	if err != nil || plain.Text != "body without content type" || plain.Headers["subject"] != "fixture" {
		t.Fatalf("plain MIME = %#v, %v", plain, err)
	}
	for _, tc := range []struct{ name, contentType, wantName string }{
		{"default", "application/octet-stream", "attachment"},
		{"name parameter", `application/octet-stream; name="contents.bin"`, "contents.bin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := ParseRaw(encodeMailFixture(
				"Subject: fixture", "Content-Type: "+tc.contentType,
				"Content-Transfer-Encoding: 8bit", "", "sample bytes",
			))
			if err != nil || len(parsed.Attachments) != 1 {
				t.Fatalf("MIME attachment = %#v, %v", parsed, err)
			}
			attachment := parsed.Attachments[0]
			raw, err := base64.StdEncoding.DecodeString(attachment.Data)
			if err != nil || attachment.Name != tc.wantName || string(raw) != "sample bytes" {
				t.Fatalf("attachment = %+v, decoded=%q, error=%v", attachment, raw, err)
			}
		})
	}
}

func TestRawMailRejectsUnsupportedEncodingAndMalformedMetadata(t *testing.T) {
	for _, tc := range []struct{ name, headers, body, want string }{
		{"content type", "Content-Type: text/plain; charset", "body", "invalid MIME content type"},
		{"transfer encoding", "Content-Transfer-Encoding: unknown", "body", "unsupported transfer encoding"},
		{"charset", "Content-Type: text/plain; charset=unknown-charset", "body", "unsupported MIME charset"},
		{"disposition", "Content-Disposition: attachment; filename=", "body", "invalid MIME disposition"},
		{"multipart", "Content-Type: multipart/mixed; boundary=fixture", "--fixture\r\nmissing header syntax\r\n\r\nbody", "invalid MIME multipart"},
		{"encoded header", "Subject: =?bad-charset?Q?Name?=", "body", "invalid encoded header"},
		{"encoded name", "Content-Type: multipart/mixed; boundary=fixture",
			"--fixture\r\nContent-Type: application/octet-stream; name=\"=?bad-charset?Q?File?=\"\r\n\r\nbody\r\n--fixture--",
			"invalid attachment name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRaw(encodeMailFixture(tc.headers, "", tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parse error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRawMailRejectsOversizedTransportEncoding(t *testing.T) {
	if _, err := ParseRaw(strings.Repeat("A", base64.StdEncoding.EncodedLen(maxMail)+1)); err == nil || !strings.Contains(err.Error(), "raw message too large") {
		t.Fatalf("oversized raw input error = %v", err)
	}
	if _, err := ParseRaw("bad base64"); err == nil || !strings.Contains(err.Error(), "invalid raw message") {
		t.Fatalf("invalid raw encoding error = %v", err)
	}
}

func encodeMailFixture(lines ...string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\r\n")))
}
