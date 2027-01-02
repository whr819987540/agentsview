package pathutil

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// IsS3Path reports whether p is an S3 URI.
func IsS3Path(p string) bool {
	return len(p) >= 5 && strings.EqualFold(p[:5], "s3://")
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func hasWindowsDrivePrefix(p string) bool {
	return len(p) >= 2 && isASCIIAlpha(p[0]) && p[1] == ':' &&
		(len(p) == 2 || p[2] == '\\' || p[2] == '/')
}

// IsWindowsPath reports whether p uses Windows path syntax (a drive letter,
// UNC prefix, leading backslash, or backslashes without a POSIX leading slash).
func IsWindowsPath(p string) bool {
	if IsS3Path(p) {
		return false
	}
	if hasWindowsDrivePrefix(p) || strings.HasPrefix(p, `\`) {
		return true
	}
	return !strings.HasPrefix(p, "/") && strings.ContainsRune(p, '\\')
}

// IsForeignPath reports whether p belongs to a non-native OS path style
// (a Windows path on a non-Windows host, or a POSIX absolute path on Windows).
func IsForeignPath(p string) bool {
	if IsS3Path(p) {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.HasPrefix(p, "/")
	}
	return IsWindowsPath(p)
}

// SeparatorForPath returns the path separator matching p's own style.
func SeparatorForPath(p string) string {
	if IsS3Path(p) {
		return "/"
	}
	if IsWindowsPath(p) {
		return `\`
	}
	if strings.ContainsRune(p, '/') {
		return "/"
	}
	return string(filepath.Separator)
}

// VolumeNamePreservingStyle returns the leading Windows drive or UNC volume
// prefix of p regardless of the host operating system, or "" for POSIX/S3 paths.
func VolumeNamePreservingStyle(p string) string {
	if !IsWindowsPath(p) {
		return ""
	}
	if hasWindowsDrivePrefix(p) {
		return p[:2]
	}
	if !strings.HasPrefix(p, `\\`) {
		return ""
	}
	norm := strings.ReplaceAll(p, "/", `\`)
	// Extended-length or device paths: \\?\UNC\host\share, \\?\C:, \\.\C:
	if len(norm) >= 4 && (norm[2] == '?' || norm[2] == '.') && norm[3] == '\\' {
		rest := norm[4:]
		if len(rest) >= 4 && strings.EqualFold(rest[:4], `UNC\`) {
			hostEnd := strings.IndexByte(rest[4:], '\\')
			if hostEnd <= 0 {
				return ""
			}
			shareStart := 4 + hostEnd + 1
			if shareStart >= len(rest) {
				return ""
			}
			shareEnd := strings.IndexByte(rest[shareStart:], '\\')
			if shareEnd == 0 {
				return ""
			}
			if shareEnd < 0 {
				return norm
			}
			return norm[:4+shareStart+shareEnd]
		}
		if hasWindowsDrivePrefix(rest) {
			return norm[:6]
		}
	}
	// Standard UNC: \\host\share
	rest := norm[2:]
	hostEnd := strings.IndexByte(rest, '\\')
	if hostEnd <= 0 {
		return ""
	}
	shareStart := hostEnd + 1
	if shareStart >= len(rest) {
		return ""
	}
	shareEnd := strings.IndexByte(rest[shareStart:], '\\')
	if shareEnd == 0 {
		return ""
	}
	if shareEnd < 0 {
		return norm
	}
	return norm[:2+shareStart+shareEnd]
}

func isUNCVolume(vol string) bool {
	if !strings.HasPrefix(vol, `\\`) {
		return false
	}
	// \\?\C: and \\.\C: are drive-letter volumes, not UNC shares.
	if len(vol) == 6 && (vol[2] == '?' || vol[2] == '.') && vol[3] == '\\' && hasWindowsDrivePrefix(vol[4:]) {
		return false
	}
	return true
}

// CleanPreservingStyle normalizes p while preserving its own separator style
// (S3 URI, Windows drive/UNC/backslash path, or POSIX path) regardless of the
// host operating system.
func CleanPreservingStyle(p string) string {
	if IsS3Path(p) {
		trimmed := strings.TrimRight(p, "/")
		if len(trimmed) < 5 {
			return "s3://"
		}
		return "s3://" + trimmed[5:]
	}
	if IsWindowsPath(p) {
		vol := VolumeNamePreservingStyle(p)
		tail := p[len(vol):]
		if vol != "" && tail == "" {
			return vol
		}
		slashTail := strings.ReplaceAll(tail, `\`, "/")
		cleaned := path.Clean(slashTail)
		if vol != "" && isUNCVolume(vol) && (cleaned == "/" || cleaned == ".") {
			return vol
		}
		return vol + strings.ReplaceAll(cleaned, "/", `\`)
	}
	return path.Clean(p)
}

// ComparisonKeyPreservingStyle returns a separator- and case-normalized key
// for comparing paths whose style may differ from the host operating system.
// Windows paths fold case; POSIX paths preserve case; S3 URIs lowercase the
// scheme and strip trailing slashes.
func ComparisonKeyPreservingStyle(p string) string {
	clean := CleanPreservingStyle(p)
	if IsWindowsPath(clean) {
		return strings.ToLower(clean)
	}
	return clean
}

// JoinPreservingStyle joins relative elements onto root while preserving root's
// own path separator style across operating systems.
func JoinPreservingStyle(root string, elems ...string) string {
	if len(elems) == 0 {
		return CleanPreservingStyle(root)
	}
	if IsS3Path(root) {
		base := CleanPreservingStyle(root)
		var parts []string
		for _, elem := range elems {
			cleaned := strings.Trim(strings.ReplaceAll(elem, `\`, "/"), "/")
			if cleaned != "" && cleaned != "." {
				parts = append(parts, cleaned)
			}
		}
		if len(parts) == 0 {
			return base
		}
		return base + "/" + strings.Join(parts, "/")
	}
	if IsWindowsPath(root) {
		base := CleanPreservingStyle(root)
		sep := `\`
		var sb strings.Builder
		sb.WriteString(base)
		for _, elem := range elems {
			if elem == "" {
				continue
			}
			styled := strings.ReplaceAll(elem, "/", `\`)
			if !strings.HasSuffix(sb.String(), sep) {
				sb.WriteString(sep)
			}
			sb.WriteString(strings.TrimLeft(styled, `\`))
		}
		return CleanPreservingStyle(sb.String())
	}
	if strings.HasPrefix(root, "/") || strings.ContainsRune(root, '/') {
		parts := make([]string, 0, len(elems)+1)
		parts = append(parts, root)
		for _, elem := range elems {
			if elem != "" {
				parts = append(parts, strings.ReplaceAll(elem, `\`, "/"))
			}
		}
		return path.Join(parts...)
	}
	parts := make([]string, 0, len(elems)+1)
	parts = append(parts, root)
	parts = append(parts, elems...)
	return filepath.Join(parts...)
}

// BasePreservingStyle returns the final path element of p using p's own
// separator style.
func BasePreservingStyle(p string) string {
	clean := CleanPreservingStyle(p)
	if IsS3Path(clean) {
		rest := strings.TrimPrefix(clean[5:], "/")
		if rest == "" {
			return ""
		}
		return path.Base(rest)
	}
	if IsWindowsPath(clean) {
		vol := VolumeNamePreservingStyle(clean)
		tail := strings.ReplaceAll(clean[len(vol):], `\`, "/")
		if tail == "" || tail == "/" {
			if vol != "" {
				return vol
			}
			return `\`
		}
		return path.Base(tail)
	}
	return path.Base(clean)
}

// DirPreservingStyle returns the parent directory of p using p's own separator
// style.
func DirPreservingStyle(p string) string {
	clean := CleanPreservingStyle(p)
	if IsS3Path(clean) {
		rest := clean[5:]
		idx := strings.LastIndexByte(rest, '/')
		if idx <= 0 {
			return clean[:5]
		}
		return clean[:5+idx]
	}
	if IsWindowsPath(clean) {
		vol := VolumeNamePreservingStyle(clean)
		tail := strings.ReplaceAll(clean[len(vol):], `\`, "/")
		if tail == "" || tail == "/" {
			return clean
		}
		d := path.Dir(tail)
		if vol != "" {
			if isUNCVolume(vol) && (d == "/" || d == ".") {
				return vol
			}
			if d == "." {
				return vol
			}
		}
		return vol + strings.ReplaceAll(d, "/", `\`)
	}
	return path.Dir(clean)
}
