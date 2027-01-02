package pathutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCleanPreservingStyle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"s3 trailing slash", "s3://bucket/prefix/", "s3://bucket/prefix"},
		{"s3 multiple slashes and uppercase scheme", "S3://Bucket/Prefix///", "s3://Bucket/Prefix"},
		{"s3 scheme only", "s3://", "s3://"},
		{"s3 uppercase scheme only", "S3://", "s3://"},
		{"posix clean", "/profiles/work/.codex-work/", "/profiles/work/.codex-work"},
		{"posix dotdot", "/profiles/work/../alt/sessions/", "/profiles/alt/sessions"},
		{"posix root", "/", "/"},
		{"windows drive", `C:\profiles\work\.codex-work\`, `C:\profiles\work\.codex-work`},
		{"windows drive forward slash", `C:/profiles/work/.codex-work/`, `C:\profiles\work\.codex-work`},
		{"windows drive dotdot", `C:\profiles\work\..\alt\sessions\`, `C:\profiles\alt\sessions`},
		{"windows drive root", `C:\`, `C:\`},
		{"windows drive root slash", `C:/`, `C:\`},
		{"windows unc", `\\fileserver\share\codex\`, `\\fileserver\share\codex`},
		{"windows unc root trailing slash", `\\fileserver\share\`, `\\fileserver\share`},
		{"windows extended drive", `\\?\C:\profiles\work\`, `\\?\C:\profiles\work`},
		{"windows extended unc", `\\?\UNC\fileserver\share\codex\`, `\\?\UNC\fileserver\share\codex`},
		{"windows root-relative", `\remote\codex-alt\`, `\remote\codex-alt`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, CleanPreservingStyle(tt.in))
		})
	}
}

func TestJoinDirBasePreservingStyle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		root     string
		elem     string
		wantJoin string
		wantDir  string
		wantBase string
	}{
		{
			name:     "posix",
			root:     "/profiles/work/.hermes",
			elem:     "sessions",
			wantJoin: "/profiles/work/.hermes/sessions",
			wantDir:  "/profiles/work/.hermes",
			wantBase: "sessions",
		},
		{
			name:     "posix root",
			root:     "/",
			elem:     "sessions",
			wantJoin: "/sessions",
			wantDir:  "/",
			wantBase: "sessions",
		},
		{
			name:     "windows drive",
			root:     `C:\profiles\work\.hermes`,
			elem:     "sessions",
			wantJoin: `C:\profiles\work\.hermes\sessions`,
			wantDir:  `C:\profiles\work\.hermes`,
			wantBase: "sessions",
		},
		{
			name:     "windows drive nested rel",
			root:     `C:\profiles\work\.pi`,
			elem:     "agent/sessions",
			wantJoin: `C:\profiles\work\.pi\agent\sessions`,
			wantDir:  `C:\profiles\work\.pi\agent`,
			wantBase: "sessions",
		},
		{
			name:     "windows drive root",
			root:     `C:\`,
			elem:     "sessions",
			wantJoin: `C:\sessions`,
			wantDir:  `C:\`,
			wantBase: "sessions",
		},
		{
			name:     "windows unc",
			root:     `\\fileserver\share\.hermes`,
			elem:     "sessions",
			wantJoin: `\\fileserver\share\.hermes\sessions`,
			wantDir:  `\\fileserver\share\.hermes`,
			wantBase: "sessions",
		},
		{
			name:     "windows unc root",
			root:     `\\fileserver\share`,
			elem:     "sessions",
			wantJoin: `\\fileserver\share\sessions`,
			wantDir:  `\\fileserver\share`,
			wantBase: "sessions",
		},
		{
			name:     "s3",
			root:     "s3://bucket/root/",
			elem:     "sessions",
			wantJoin: "s3://bucket/root/sessions",
			wantDir:  "s3://bucket/root",
			wantBase: "sessions",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			joined := JoinPreservingStyle(tt.root, tt.elem)
			assert.Equal(t, tt.wantJoin, joined)
			assert.Equal(t, tt.wantDir, DirPreservingStyle(joined))
			assert.Equal(t, tt.wantBase, BasePreservingStyle(joined))
		})
	}
}
