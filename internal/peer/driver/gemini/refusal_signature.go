package gemini

import "strings"

const sandboxApplyRefusalSignature = "sandbox-exec: sandbox_apply: Operation not permitted"

type sandboxApplyDetection int

const (
	sandboxApplyNotDetected sandboxApplyDetection = iota
	// sandboxApplyHard: the signature appeared in stderr or agyEnv.Error —
	// channels this driver itself captured, never model-authored text, so
	// a match there cannot be spoofed by prompt content. Reclassify to
	// driver_contract_violation unconditionally.
	sandboxApplyHard
	// sandboxApplySoft: the signature appeared ONLY in agyEnv.Response —
	// text the model itself produced, and therefore spoofable. Must NOT
	// change the envelope's status; the caller adds a warning instead.
	sandboxApplySoft
)

func detectSandboxApplyRefusal(response, agyErr, stderr string) (payload string, detection sandboxApplyDetection) {
	for _, s := range []string{stderr, agyErr} {
		if strings.Contains(s, sandboxApplyRefusalSignature) {
			return s, sandboxApplyHard
		}
	}
	if strings.Contains(response, sandboxApplyRefusalSignature) {
		return response, sandboxApplySoft
	}
	return "", sandboxApplyNotDetected
}

const warningCodeSandboxApplyPossible = "gemini_sandbox_apply_possible"
