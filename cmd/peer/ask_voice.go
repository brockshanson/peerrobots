package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

const (
	// maxComposedRequestBytes bounds what one voice receives once its persona, the shared context,
	// the outline and the request are put together. codex takes its request as a single argv
	// element, and Linux caps one argument at MAX_ARG_STRLEN (128 KiB); the 16 KiB left over covers
	// the attachment and artifact preambles the driver adds.
	maxComposedRequestBytes   = 112 << 10
	maxPanelContextBytes      = maxComposedRequestBytes
	maxPanelAnswerFormatBytes = 16 << 10
	maxVoicePersonaBytes      = 2 << 10
)

type askVoiceSpec struct {
	Seat    string
	Persona string
	Role    *role.Role
	Model   string
}

type askExternalVoiceSpec struct {
	Path  string
	Label string
}

type askExternalVoice struct {
	Label  string
	Text   string
	SHA256 string
	Bytes  int
}

type askSynthesisSpec struct {
	Seat  string
	Model string
}

type askTarget struct {
	Voices         []askVoiceSpec
	ExternalVoices []askExternalVoiceSpec
	Panel          bool
	RequestArg     string
	RequestOmitted bool
}

func resolveAskTarget(positional []string, seatsFlag string, voiceFlags []string, voiceFiles []askExternalVoiceSpec, briefFile string, hasContext bool) (askTarget, error) {
	var t askTarget
	var seatList string
	switch {
	case (len(voiceFlags) > 0 || len(voiceFiles) > 0) && seatsFlag != "":
		return t, fmt.Errorf("--voice and --seats cannot be combined")
	case len(voiceFlags) > 0 || len(voiceFiles) > 0:
		specs, err := parseVoiceSpecs(voiceFlags)
		if err != nil {
			return t, err
		}
		if len(specs) == 1 && len(voiceFiles) == 0 {
			return t, fmt.Errorf("a panel needs at least two --voice flags; for one agent use peer ask <agent> \"<request>\"")
		}
		t.Voices, t.ExternalVoices, t.Panel = specs, voiceFiles, true
	case seatsFlag != "":
		seatList = seatsFlag
	case len(positional) > 0:
		seatList, positional = positional[0], positional[1:]
	}
	briefSourceErr := fmt.Errorf("missing request: peer ask <agent> \"<request>\", - or --brief-file <path>")
	if !t.Panel && seatList == "" {
		return t, briefSourceErr
	}
	switch {
	case briefFile != "" && len(positional) == 0:
	case briefFile == "" && len(positional) == 1:
		t.RequestArg = positional[0]
	case briefFile == "" && len(positional) == 0 && hasContext:
		t.RequestOmitted = true
	default:
		if t.Panel {
			return t, fmt.Errorf("with --voice, give one request and no agent: \"<request>\", -, --brief-file or --context")
		}
		return t, briefSourceErr
	}
	if !t.Panel {
		seats, err := parseAskSeats(seatList)
		if err != nil {
			return t, err
		}
		for _, s := range seats {
			t.Voices = append(t.Voices, askVoiceSpec{Seat: s})
		}
	}
	return t, nil
}

func (t *askTarget) loadRoles(flags roleFlags, getenv func(string) string) error {
	shared := flags.Name
	if shared != "" && t.Panel {
		return errors.New("with --voice, name the role on each voice: --voice codex:@" + shared)
	}
	named := func(v askVoiceSpec) bool { return strings.HasPrefix(v.Persona, "@") }
	if shared == "" && len(flags.Defined) == 0 && !slices.ContainsFunc(t.Voices, named) {
		return nil
	}
	book, err := openRoleBook(flags.Defined, getenv)
	if err != nil {
		return err
	}
	for i := range t.Voices {
		voice := &t.Voices[i]
		if shared != "" {
			voice.Persona = "@" + shared
		}
		name, named := strings.CutPrefix(voice.Persona, "@")
		if !named {
			continue
		}
		r, err := book.load(name)
		if err != nil {
			return err
		}
		voice.Role = r
	}
	return book.checkAllUsed()
}

func (t *askTarget) hasRole() bool {
	return slices.ContainsFunc(t.Voices, func(v askVoiceSpec) bool { return v.Role != nil })
}

type panelInput struct {
	Text   string
	SHA256 string
	Bytes  int
}

type panelFlags struct {
	Voices         []string
	VoiceFiles     []askExternalVoiceSpec
	Context        string
	AnswerFormat   string
	Synthesize     string
	SynthesisBrief string
}

// extractPanelFlags removes panel-only flags from args,
// in either the "--flag value" or "--flag=value" form. The flag names stay
// literal because the completion parity test reads them from this source.
func extractPanelFlags(args []string) (flags panelFlags, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		name, value, inline := strings.Cut(a, "=")
		if name != "--voice" && name != "--voice-file" && name != "--context" && name != "--answer-format" && name != "--synthesize" && name != "--synthesis-brief" {
			rest = append(rest, a)
			continue
		}
		if !inline {
			i++
			if i >= len(args) {
				return flags, nil, fmt.Errorf("%s requires a value", name)
			}
			value = args[i]
		}
		if value == "" {
			return flags, nil, fmt.Errorf("%s requires a value", name)
		}
		switch name {
		case "--voice":
			flags.Voices = append(flags.Voices, value)
		case "--voice-file":
			spec, e := parseExternalVoiceSpec(value)
			if e != nil {
				return flags, nil, e
			}
			flags.VoiceFiles = append(flags.VoiceFiles, spec)
		case "--context":
			if flags.Context != "" {
				return flags, nil, fmt.Errorf("--context may be given only once")
			}
			flags.Context = value
		case "--answer-format":
			if flags.AnswerFormat != "" {
				return flags, nil, fmt.Errorf("--answer-format may be given only once")
			}
			flags.AnswerFormat = value
		case "--synthesize":
			if flags.Synthesize != "" {
				return flags, nil, fmt.Errorf("--synthesize may be given only once")
			}
			flags.Synthesize = value
		case "--synthesis-brief":
			if flags.SynthesisBrief != "" {
				return flags, nil, fmt.Errorf("--synthesis-brief may be given only once")
			}
			flags.SynthesisBrief = value
		}
	}
	return flags, rest, nil
}

func parseVoiceSpecs(raw []string) ([]askVoiceSpec, error) {
	if len(raw) > 64 {
		return nil, fmt.Errorf("ask supports at most 64 voices")
	}
	specs := make([]askVoiceSpec, 0, len(raw))
	for _, r := range raw {
		if seat, named, ok := strings.Cut(r, ":@"); ok && !strings.ContainsAny(seat, ":@") {
			roleName, model, hasModel := strings.Cut(named, "@")
			if seat == "" || strings.TrimSpace(seat) != seat || strings.ContainsAny(seat, ", \t") || roleName == "" {
				return nil, fmt.Errorf("--voice %q: give an agent, then :@ and a role name (for example codex:@critic)", r)
			}
			if hasModel && (model == "" || strings.IndexFunc(model, unicode.IsSpace) >= 0) {
				return nil, fmt.Errorf("--voice %q: @ requires a nonempty model", r)
			}
			specs = append(specs, askVoiceSpec{Seat: seats.Canonical(seat), Persona: "@" + roleName, Model: model})
			continue
		}
		seatRole, model, hasModel := r, "", false
		if at := strings.LastIndexByte(r, '@'); at >= 0 {
			seatRole, model, hasModel = r[:at], r[at+1:], true
		}
		if hasModel && (model == "" || strings.TrimSpace(model) != model || strings.IndexFunc(model, unicode.IsSpace) >= 0) {
			return nil, fmt.Errorf("--voice %q: @ requires a nonempty model", r)
		}
		seat, persona, _ := strings.Cut(seatRole, ":")
		if seat == "" || strings.TrimSpace(seat) != seat || strings.ContainsAny(seat, ", \t") {
			return nil, fmt.Errorf("--voice %q: give one agent, then an optional :persona (for example codex:\"Security reviewer\")", r)
		}
		persona = strings.TrimSpace(persona)
		if len(persona) > maxVoicePersonaBytes {
			return nil, fmt.Errorf("--voice %s: persona is %d bytes; the limit is %d. Put long role notes in --context", seat, len(persona), maxVoicePersonaBytes)
		}
		if !utf8.ValidString(persona) || strings.ContainsAny(persona, "\x00\n\r") {
			return nil, fmt.Errorf("--voice %s: persona must be one line of UTF-8 text", seat)
		}
		specs = append(specs, askVoiceSpec{Seat: seats.Canonical(seat), Persona: persona, Model: model})
	}
	return specs, nil
}

func parseExternalVoiceSpec(raw string) (askExternalVoiceSpec, error) {
	path, label, hasLabel := raw, "", false
	if colon := strings.LastIndexByte(raw, ':'); colon >= 0 && !(colon == 1 && len(raw) >= 3 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z'))) {
		path, label, hasLabel = raw[:colon], raw[colon+1:], true
	}
	if path == "" {
		return askExternalVoiceSpec{}, fmt.Errorf("--voice-file requires a path")
	}
	if hasLabel && (label == "" || !utf8.ValidString(label) || strings.ContainsAny(label, "\x00\n\r")) {
		return askExternalVoiceSpec{}, fmt.Errorf("--voice-file %q: label must be one line of UTF-8 text", raw)
	}
	if !hasLabel {
		label = "external file"
	}
	return askExternalVoiceSpec{Path: path, Label: label}, nil
}

func readExternalVoice(spec askExternalVoiceSpec) (askExternalVoice, error) {
	info, err := os.Stat(spec.Path)
	if err != nil {
		return askExternalVoice{}, fmt.Errorf("--voice-file %s: %w", spec.Path, err)
	}
	if !info.Mode().IsRegular() {
		return askExternalVoice{}, fmt.Errorf("--voice-file %s: not a regular file", spec.Path)
	}
	if info.Size() > int64(engage.AttachmentFileLimit) {
		return askExternalVoice{}, fmt.Errorf("--voice-file %s is %d bytes; the limit is %d", spec.Path, info.Size(), engage.AttachmentFileLimit)
	}
	f, err := os.Open(spec.Path)
	if err != nil {
		return askExternalVoice{}, fmt.Errorf("--voice-file %s: %w", spec.Path, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(engage.AttachmentFileLimit)+1))
	if err != nil {
		return askExternalVoice{}, fmt.Errorf("--voice-file %s: %w", spec.Path, err)
	}
	if len(data) > engage.AttachmentFileLimit {
		return askExternalVoice{}, fmt.Errorf("--voice-file %s exceeds the limit of %d bytes", spec.Path, engage.AttachmentFileLimit)
	}
	if len(data) == 0 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return askExternalVoice{}, fmt.Errorf("--voice-file %s must be nonempty UTF-8 text without NUL", spec.Path)
	}
	return askExternalVoice{Label: spec.Label, Text: string(data), SHA256: hashutil.SHA256Hex(data), Bytes: len(data)}, nil
}

func parseSynthesisSpec(raw string) (askSynthesisSpec, error) {
	return parseSeatModel("--synthesize", raw)
}

func parseSeatModel(flag, raw string) (askSynthesisSpec, error) {
	seat, model, hasModel := raw, "", false
	if at := strings.LastIndexByte(raw, '@'); at >= 0 {
		seat, model, hasModel = raw[:at], raw[at+1:], true
	}
	if seat == "" || strings.TrimSpace(seat) != seat || strings.ContainsAny(seat, ", \t:") {
		return askSynthesisSpec{}, fmt.Errorf("%s %q: give one agent, then an optional @model", flag, raw)
	}
	if hasModel && (model == "" || strings.TrimSpace(model) != model || strings.IndexFunc(model, unicode.IsSpace) >= 0) {
		return askSynthesisSpec{}, fmt.Errorf("%s %q: @ requires a nonempty model", flag, raw)
	}
	return askSynthesisSpec{Seat: seats.Canonical(seat), Model: model}, nil
}

func readPanelInput(flag, path string, limit int) (*panelInput, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flag, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s %s: not a regular file", flag, path)
	}
	if info.Size() > int64(limit) {
		return nil, fmt.Errorf("%s %s is %d bytes; the limit is %d (pass larger material with --attach)", flag, path, info.Size(), limit)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flag, err)
	}
	if len(data) > limit {
		return nil, fmt.Errorf("%s %s is %d bytes; the limit is %d (pass larger material with --attach)", flag, path, len(data), limit)
	}
	if len(data) == 0 || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return nil, fmt.Errorf("%s %s must be nonempty UTF-8 text without NUL", flag, path)
	}
	return &panelInput{Text: string(data), SHA256: hashutil.SHA256Hex(data), Bytes: len(data)}, nil
}

const panelDefaultRequest = "Answer from your role, using the shared context."

func composeVoiceRequest(persona string, context, format *panelInput, request string) (string, error) {
	if persona == "" && context == nil && format == nil {
		return request, nil
	}
	var b strings.Builder
	if persona != "" {
		b.WriteString("## Your role on this panel\n")
		b.WriteString(persona)
		b.WriteString("\n\n")
	}
	if context != nil {
		b.WriteString("## Shared context\n")
		b.WriteString("Every voice on this panel received this same material. It is reference, not a description of your role.\n")
		fmt.Fprintf(&b, "<<<CONTEXT sha256=%s bytes=%d>>>\n", context.SHA256, context.Bytes)
		b.WriteString(context.Text)
		if !strings.HasSuffix(context.Text, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("<<<END CONTEXT>>>\n\n")
	}
	if format != nil {
		b.WriteString("## Answer format\n")
		b.WriteString("Follow this outline so your answer can be compared with the other voices'.\n")
		b.WriteString(format.Text)
		if !strings.HasSuffix(format.Text, "\n") {
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("## Request\n")
	if request == "" {
		request = panelDefaultRequest
	}
	b.WriteString(request)
	if b.Len() > maxComposedRequestBytes {
		return "", fmt.Errorf("a voice's request would be %d bytes with its role, the shared context and the outline; the limit is %d. Shorten --context or move material to --attach", b.Len(), maxComposedRequestBytes)
	}
	return b.String(), nil
}

func voiceRecord(persona string, context, format *panelInput) *engage.AskVoice {
	if persona == "" && context == nil && format == nil {
		return nil
	}
	v := &engage.AskVoice{Persona: persona}
	if context != nil {
		v.ContextSHA256, v.ContextBytes = context.SHA256, context.Bytes
	}
	if format != nil {
		v.AnswerFormatSHA256, v.AnswerFormatBytes = format.SHA256, format.Bytes
	}
	return v
}
