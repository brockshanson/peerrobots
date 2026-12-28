package leash

import "github.com/peerrobots/peerrobots/internal/peer/procjob"

func Hold(pid int) (release func()) {
	job, err := procjob.Attach(pid)
	if err != nil {
		return func() {}
	}
	return func() { _ = job.LetGo() }
}
