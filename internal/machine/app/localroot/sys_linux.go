//go:build linux

package localroot

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

func victimOpenFlags() int {
	return os.O_RDONLY | syscall.O_NOFOLLOW
}

func fileIDsOfFile(_ *os.File, fi fs.FileInfo) (nodeID, fileID string) {
	return fileIDsFromStat(fi)
}

func fileIDsFromStat(fi fs.FileInfo) (nodeID, fileID string) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return "", ""
	}
	nodeID = fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	ctimeNS := int64(st.Ctim.Sec)*1e9 + int64(st.Ctim.Nsec)
	fileID = fmt.Sprintf("%d:%d:%d:%d", st.Dev, st.Ino, ctimeNS, fi.Size())
	return nodeID, fileID
}
