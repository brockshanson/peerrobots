package main

const (
	winDetachedProcess        = 0x00000008
	winCreateNewProcessGroup  = 0x00000200
	winCreateBreakawayFromJob = 0x01000000
	winCreateNoWindow         = 0x08000000
)

func windowsDetachFlags(breakaway bool) uint32 {
	flags := uint32(winCreateNewProcessGroup | winCreateNoWindow)
	if breakaway {
		flags |= winCreateBreakawayFromJob
	}
	return flags
}
