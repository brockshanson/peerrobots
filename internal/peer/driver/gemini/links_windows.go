package gemini

import "io/fs"

func sharesItsFile(fs.FileInfo) bool { return false }
