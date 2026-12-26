package shell

import "golang.org/x/sys/windows"

// defaultDownloadDir asks Windows for the Downloads folder, which the user may
// have moved. It is empty when Windows cannot say.
func defaultDownloadDir() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
	if err != nil {
		return ""
	}
	return dir
}
