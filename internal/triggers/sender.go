package triggers

import (
	"fmt"
	"net/http"
	"strings"
)

// maxSignaturePrefix bounds the custom preset's signature prefix.
const maxSignaturePrefix = 32

// spec is how this trigger authenticates: its fixed preset's arrangement
// or, for the custom preset, the one its own settings describe (backlog
// 2.151). ok is false for an unknown preset and for a custom trigger whose
// settings are incomplete; such a trigger authenticates nothing.
func (t Trigger) spec() (presetSpec, bool) {
	if t.Preset != PresetCustom {
		return preset(t.Preset)
	}
	if (t.CustomAuth != AuthHMAC && t.CustomAuth != AuthToken) || t.CustomSignatureHeader == "" {
		return presetSpec{}, false
	}
	return presetSpec{auth: t.CustomAuth, header: t.CustomSignatureHeader, prefix: t.CustomSignaturePrefix}, true
}

// TakesTimestampHeader reports whether a trigger with preset p (and, for
// the custom preset, auth a) can have a timestamp header: the pulsix
// preset, and the custom preset with hmac. checkSender enforces the same
// rule.
func TakesTimestampHeader(p Preset, a Auth) bool {
	return p == PresetPulsix || (p == PresetCustom && a == AuthHMAC)
}

// checkSender validates how a trigger's senders authenticate and returns
// the input with the custom preset's header names in canonical form. The
// fixed presets keep their rules: no custom setting, a timestamp header
// for pulsix only (stored as given, as before).
func checkSender(in Input) (Input, error) {
	if in.Preset != PresetCustom {
		if _, ok := preset(in.Preset); !ok {
			return in, fmt.Errorf("%w: preset must be pulsix, github, gitea, gitlab, bearer or custom", ErrInvalidInput)
		}
		if in.CustomAuth != "" || in.CustomSignatureHeader != "" || in.CustomSignaturePrefix != "" {
			return in, fmt.Errorf("%w: auth, signature header and signature prefix are settings of the custom preset only", ErrInvalidInput)
		}
		if in.TimestampHeader == "" {
			return in, nil
		}
		if !headerNameRE.MatchString(in.TimestampHeader) {
			return in, fmt.Errorf("%w: timestamp header must be a header name", ErrInvalidInput)
		}
		// GitHub and Gitea never sign "<timestamp>.<body>" (their real
		// senders would fail every genuine delivery), and GitLab's and
		// bearer's token does not bind a timestamp at all, so the replay
		// window would add nothing (Task 9 review, Minor 3).
		if in.Preset != PresetPulsix {
			return in, fmt.Errorf("%w: a timestamp header is only supported for the pulsix preset and the custom preset with hmac", ErrInvalidInput)
		}
		return in, nil
	}
	if in.CustomAuth != AuthHMAC && in.CustomAuth != AuthToken {
		return in, fmt.Errorf("%w: the custom preset needs auth hmac or token", ErrInvalidInput)
	}
	if in.CustomSignatureHeader == "" {
		return in, fmt.Errorf("%w: the custom preset needs a signature header", ErrInvalidInput)
	}
	if !headerNameRE.MatchString(in.CustomSignatureHeader) {
		return in, fmt.Errorf("%w: signature header must be a header name", ErrInvalidInput)
	}
	in.CustomSignatureHeader = http.CanonicalHeaderKey(in.CustomSignatureHeader)
	if reservedHeader(in.CustomSignatureHeader) {
		return in, fmt.Errorf("%w: %s cannot carry the signature: a proxy sets or rewrites it, or it carries something else", ErrInvalidInput, in.CustomSignatureHeader)
	}
	if err := checkSignaturePrefix(in.CustomSignaturePrefix); err != nil {
		return in, err
	}
	if in.TimestampHeader == "" {
		return in, nil
	}
	if in.CustomAuth != AuthHMAC {
		return in, fmt.Errorf("%w: a timestamp header needs auth hmac: a token does not bind the timestamp", ErrInvalidInput)
	}
	if !headerNameRE.MatchString(in.TimestampHeader) {
		return in, fmt.Errorf("%w: timestamp header must be a header name", ErrInvalidInput)
	}
	in.TimestampHeader = http.CanonicalHeaderKey(in.TimestampHeader)
	if in.TimestampHeader == in.CustomSignatureHeader {
		return in, fmt.Errorf("%w: the signature and the timestamp need two different headers", ErrInvalidInput)
	}
	return in, nil
}

// reservedHeader reports whether a proxy sets, rewrites or strips the
// header, or it carries something else, so it cannot carry a signature.
// The hop-by-hop headers (Te, Trailer, Upgrade, Keep-Alive and the Proxy-
// ones) never reach Pulsix behind a reverse proxy, so a trigger waiting for
// one could never authenticate (fix round 1). name is in canonical form.
// Authorization stays allowed: a token travels there. User-Agent and
// Referer stay allowed as well (owner's ruling).
func reservedHeader(name string) bool {
	switch name {
	case "Host", "Cookie", "Content-Length", "Content-Type", "Transfer-Encoding", "Connection", "Forwarded", "X-Real-Ip",
		"Te", "Trailer", "Upgrade", "Keep-Alive", "Proxy-Authorization", "Proxy-Connection", "Proxy-Authenticate":
		return true
	}
	return strings.HasPrefix(name, "X-Forwarded-")
}

// checkSignaturePrefix allows printable ASCII up to maxSignaturePrefix
// characters. A leading space is refused: the presented value is trimmed
// before the prefix is compared, so such a prefix could never match.
func checkSignaturePrefix(p string) error {
	if len(p) > maxSignaturePrefix {
		return fmt.Errorf("%w: signature prefix is at most %d characters", ErrInvalidInput, maxSignaturePrefix)
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] > 0x7e {
			return fmt.Errorf("%w: signature prefix must be printable ASCII without line breaks", ErrInvalidInput)
		}
	}
	if strings.HasPrefix(p, " ") {
		return fmt.Errorf("%w: signature prefix cannot start with a space", ErrInvalidInput)
	}
	return nil
}
