package seatfile

// FileID is the same for every hard link to one file.
type FileID struct{ volume, file uint64 }

func Identify(path string) (FileID, uint64, error) { return identify(path) }
