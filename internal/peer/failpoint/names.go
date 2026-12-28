package failpoint

const (
	RegistryCreateAfterOpen      = "registry.create.after-open"
	RegistryUpdateAfterLock      = "registry.update.after-lock"
	RegistryUpdateAfterTempWrite = "registry.update.after-temp-write"
	RegistryUpdateAfterRename    = "registry.update.after-rename"

	EnvelopeStoreBeforeCreate = "envelope.store-if-absent.before-create"
	EnvelopeStoreAfterCreate  = "envelope.store-if-absent.after-create"

	EventsAppendBeforeWrite = "events.append.before-write"
	EventsAppendAfterWrite  = "events.append.after-write"
)
