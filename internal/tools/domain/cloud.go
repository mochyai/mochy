package domain

import (
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
)

// Names of the cloud tools and of the object tools (old tools.go and
// infra/storage/s3_tools.go).
const (
	ToolCloudPull      = "cloud_pull"
	ToolCloudPush      = "cloud_push"
	ToolCloudTree      = "cloud_tree"
	ToolGetDownloadURL = "get_download_url"
	ToolGetObjectInfo  = "get_object_info"
	ToolDeleteObject   = "delete_object"
)

// IsCloudTool reports whether name is a cloud-space tool (current unified
// file-space tools or retired tools such as FileDownloadLink, cloud_pull, and
// get_download_url kept for historical transcript compatibility).
func IsCloudTool(name string) bool {
	switch name {
	case ToolCopy, ToolMove, ToolFileInfo, ToolFileDownloadLink,
		ToolCloudPull, ToolCloudPush, ToolCloudTree,
		ToolGetDownloadURL, ToolGetObjectInfo, ToolDeleteObject:
		return true
	default:
		return false
	}
}

// GroupS3 is the legacy object tools' group; preserved so existing presets
// selecting "s3" keep space-only access to the unified FS tools.
const GroupS3 = "s3"

// Bulk transfer budgets:
// BulkConcurrency object-store requests at once, BulkMemory file bytes in
// flight; a world that moves files one at a time moves them in batches of
// BatchBytes, BatchConcurrency batches at once, leaving a user machine's
// request slots for the agent's other calls.
const (
	BulkConcurrency  = 32
	BulkMemory       = 128 << 20
	BatchBytes       = 8 << 20
	BatchConcurrency = 4
)

// FileTooLargeTransfer is the refusal of a file over the size limit.
func FileTooLargeTransfer(name string, size, limit int64) error {
	return fmt.Errorf("file too large: %s (%d bytes, max %d)", name, size, limit)
}

// PullRel is where a cloud file at p lands below a copied prefix: its
// path below the prefix, or its name when the prefix is the file.
func PullRel(prefix, p string) string {
	if p == prefix {
		return path.Base(p)
	}
	if prefix == "" {
		return p
	}
	return strings.TrimPrefix(p, prefix+"/")
}

// SafeRel reports whether rel is relative and cannot leave its root.
func SafeRel(rel string) bool {
	if rel == "" || strings.HasPrefix(rel, "/") {
		return false
	}
	return !slices.Contains(strings.Split(rel, "/"), "..")
}

// ArchiveRel maps an archive entry of a copied root to the path relative to
// it: a directory's archive is rooted at its name, which is taken off; a
// single file's maps to "". An entry outside the root is not ok.
func ArchiveRel(name string, isDir bool) (string, bool) {
	name = strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
	if name == "" || !SafeRel(name) {
		return "", false
	}
	if !isDir {
		return "", true
	}
	_, rel, found := strings.Cut(name, "/")
	if !found {
		return "", false
	}
	rel = path.Clean(rel)
	return rel, SafeRel(rel)
}

// JoinCloud joins a cloud destination and a path relative to it.
func JoinCloud(dest, rel string) string {
	switch {
	case rel == "":
		return dest
	case dest == "":
		return rel
	}
	return dest + "/" + rel
}

// SplitBatches groups items in order into runs of at most BatchBytes; an
// item larger than that runs alone.
func SplitBatches[T any](items []T, size func(T) int64) [][]T {
	var batches [][]T
	var cur []T
	var n int64
	for _, it := range items {
		if len(cur) > 0 && n+size(it) > BatchBytes {
			batches = append(batches, cur)
			cur, n = nil, 0
		}
		cur = append(cur, it)
		n += size(it)
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	return batches
}

// MemWeight is a file's share of the bulk memory budget, capped so a
// single large file can still take the whole budget.
func MemWeight(size int64) int64 { return min(max(size, 1), BulkMemory) }

// TransferDetails is the details text: the first MaxDetails files
// sorted, then how many more there were.
func TransferDetails(details []string, total int) string {
	lines := slices.Sorted(slices.Values(details))
	if len(details) < total {
		lines = append(lines, fmt.Sprintf("... and %d more", total-len(details)))
	}
	return strings.Join(lines, "\n")
}

// MaxDetails is how many files a transfer names.
const MaxDetails = 20

// extTypes are the media types the old cloud tools named a file by its
// extension; any other file is sniffed.
var extTypes = map[string]string{
	".pdf": "application/pdf", ".json": "application/json", ".csv": "text/csv", ".txt": "text/plain",
	".html": "text/html", ".htm": "text/html", ".xml": "application/xml", ".zip": "application/zip",
	".tar": "application/x-tar", ".gz": "application/gzip", ".gzip": "application/gzip", ".png": "image/png",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".svg": "image/svg+xml",
	".mp3": "audio/mpeg", ".mp4": "video/mp4", ".webm": "video/webm", ".py": "text/x-python",
	".go": "text/x-go", ".js": "text/javascript", ".ts": "text/typescript", ".md": "text/markdown",
	".yaml": "text/yaml", ".yml": "text/yaml",
}

// UploadMediaType is the media type a pushed file is stored with: by its
// extension, else sniffed from its bytes, else octet-stream.
func UploadMediaType(name string, data []byte) string {
	if mt, ok := extTypes[strings.ToLower(path.Ext(name))]; ok {
		return mt
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}
