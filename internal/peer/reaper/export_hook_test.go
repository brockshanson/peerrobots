package reaper

func SetReapInspectHook(f func()) { reapInspectHook = f }

func SetReapForceHook(f func(step string)) { reapForceHook = f }
