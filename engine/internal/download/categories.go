package download

import (
	"path/filepath"
	"strings"
)

// kindByExt files a download into one of the category folders. The lists are
// deliberately flat: a download manager is not a content classifier, and a
// wrong guess is worse than "其他".
var kindByExt = map[string]string{
	"mp4": "video", "mkv": "video", "avi": "video", "mov": "video", "wmv": "video",
	"flv": "video", "webm": "video", "m4v": "video", "ts": "video", "mpg": "video",
	"mpeg": "video", "rmvb": "video", "3gp": "video", "m2ts": "video",

	"mp3": "audio", "flac": "audio", "wav": "audio", "aac": "audio", "ogg": "audio",
	"m4a": "audio", "opus": "audio", "wma": "audio", "ape": "audio", "aiff": "audio",

	"jpg": "image", "jpeg": "image", "png": "image", "gif": "image", "webp": "image",
	"bmp": "image", "svg": "image", "ico": "image", "tif": "image", "tiff": "image",
	"heic": "image", "avif": "image", "raw": "image", "psd": "image",

	"pdf": "document", "doc": "document", "docx": "document", "xls": "document",
	"xlsx": "document", "ppt": "document", "pptx": "document", "txt": "document",
	"md": "document", "rtf": "document", "odt": "document", "ods": "document",
	"csv": "document", "epub": "document", "mobi": "document", "djvu": "document",

	"zip": "archive", "rar": "archive", "7z": "archive", "tar": "archive",
	"gz": "archive", "bz2": "archive", "xz": "archive", "zst": "archive",
	"iso": "archive", "dmg": "archive", "cab": "archive",

	"exe": "program", "msi": "program", "msix": "program", "apk": "program",
	"deb": "program", "rpm": "program", "pkg": "program", "appimage": "program",
	"jar": "program", "whl": "program",
}

// kindForFile maps a file name to a category key. Unknown extensions land in
// "other" so the file never gets lost.
func kindForFile(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if kind, ok := kindByExt[ext]; ok {
		return kind
	}
	return "other"
}

// categorySubdir returns the folder a download belongs in, or "" when filing
// is switched off (or the folder name is empty).
func (m *Manager) categorySubdir(name string) string {
	s := m.settings.Get()
	if !s.CategoriesEnabled {
		return ""
	}
	return strings.TrimSpace(s.CategoryDirs[kindForFile(name)])
}
