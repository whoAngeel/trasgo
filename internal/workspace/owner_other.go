//go:build !linux

package workspace

import "os"

func checkOwner(_ os.FileInfo) error {
	return nil
}
