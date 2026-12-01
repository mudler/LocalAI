package contract

import "regexp"

// Limits apply only to chat publication, not existing artifact downloads.
const MaxChatOutputs = 3
const MaxOutputPreview = 2048

var chatFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,47}$`)

func ValidChatOutputName(name string) bool { return chatFileName.MatchString(name) }
