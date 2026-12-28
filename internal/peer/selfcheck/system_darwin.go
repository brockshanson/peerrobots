package selfcheck

import "golang.org/x/sys/unix"

func (s *System) measure() (err error) {
	for name, field := range map[string]*string{"kern.osversion": &s.Build, "kern.version": &s.Kernel, "hw.machine": &s.CPU} {
		if *field, err = unix.Sysctl(name); err != nil {
			return err
		}
	}
	return nil
}
