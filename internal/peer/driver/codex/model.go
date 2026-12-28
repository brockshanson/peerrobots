package codex

// DefaultModel is the driver-owned default, used by
// internal/peer/askseat.ResolveModel when no override resolves. Model
// resolution itself (env precedence, the PEER_MODEL/CODEX_MODEL deprecation
// aliases, the --model flag) lives in the one shared resolver,
// internal/peer/askseat; this driver package does not implement its own
// ResolveModel.
const DefaultModel = "gpt-5.6-terra"

// DefaultEffort is the driver-owned default reasoning effort, used by
// internal/peer/askseat.ResolveEffort when neither --effort nor
// $PEER_EFFORT_CODEX resolves one. Matches peer-consult.sh's historical
// default and Config's own zero-value fill in New().
const DefaultEffort = "xhigh"
