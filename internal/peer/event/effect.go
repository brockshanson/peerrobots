package event

type effectRegistration struct{ callback func() interface{} }

// SetEffectObserver registers one producer's bounded sampler. Cleanup removes
// only that registration, so an old worker cannot remove a replacement. The
// callback runs before the append mutex: Git latency never holds framing's
// critical section, and callbacks must not recursively append events.
func (w *Writer) SetEffectObserver(id string, callback func() interface{}) func() {
	entry := &effectRegistration{callback: callback}
	w.effectMu.Lock()
	if w.effectObservers == nil {
		w.effectObservers = map[string]*effectRegistration{}
	}
	w.effectObservers[id] = entry
	w.effectMu.Unlock()
	return func() {
		w.effectMu.Lock()
		if w.effectObservers[id] == entry {
			delete(w.effectObservers, id)
		}
		w.effectMu.Unlock()
	}
}
func (w *Writer) effectData(id string, kind EventType, data map[string]interface{}) map[string]interface{} {
	switch kind {
	case ToolUsePost, LeaseRenewed, EngagementCaptured, EngagementFailed:
	default:
		return data
	}
	w.effectMu.Lock()
	fn := w.effectObservers[id]
	w.effectMu.Unlock()
	if fn == nil {
		return data
	}
	observation := fn.callback()
	out := make(map[string]interface{}, len(data)+1)
	for k, v := range data {
		out[k] = v
	}
	out["effect_observation"] = observation
	return out
}
