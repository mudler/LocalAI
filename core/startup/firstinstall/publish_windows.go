// SPDX-License-Identifier: MIT
package firstinstall

import (
	"os"

	"golang.org/x/sys/windows"
)

func publish(stage, data string) error {
	src, err := windows.UTF16PtrFromString(stage)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(data)
	if err != nil {
		return err
	}
	return windows.MoveFile(src, dst)
}

func ownedDirectory(path string, _ os.FileInfo) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && owner.Equals(user.User.Sid)
}
