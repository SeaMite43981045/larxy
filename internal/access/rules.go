package access

import (
	"fmt"
	"net/netip"
	"strings"
)

// RuleSet is a compiled pair of allow and deny lists for addresses and player names.
//
// It exists so that the global rules and a route's own rules are the same code. Two
// implementations of "which list wins" would eventually disagree, and the one that
// disagreed would be the one nobody was looking at.
//
// The precedence within a set is always the same: the allow list wins. An address or
// name on both lists is allowed.
type RuleSet struct {
	allowAddrs []netip.Prefix
	denyAddrs  []netip.Prefix

	allowNames map[string]struct{}
	denyNames  map[string]struct{}
}

// Rules is the uncompiled form, matching how it is configured, stored and sent to
// the panel.
//
// The tags are what the configuration file, the API and the route view all use. Go
// field names would serialize as "DenyIPs" and a client reading "deny_ips" would
// get undefined — which is exactly how this was first written.
type Rules struct {
	AllowIPs   []string `json:"allow_ips"`
	DenyIPs    []string `json:"deny_ips"`
	AllowNames []string `json:"allow_names"`
	DenyNames  []string `json:"deny_names"`
}

// CompileRules parses and validates a rule set.
func CompileRules(rules Rules) (*RuleSet, error) {
	set := &RuleSet{}
	var err error
	if set.allowAddrs, err = parsePrefixes("allow", rules.AllowIPs); err != nil {
		return nil, err
	}
	if set.denyAddrs, err = parsePrefixes("deny", rules.DenyIPs); err != nil {
		return nil, err
	}
	set.allowNames = nameSet(rules.AllowNames)
	set.denyNames = nameSet(rules.DenyNames)
	return set, nil
}

// Empty reports whether the set would allow everything.
//
// Callers use it to skip work that only matters when a rule exists — reading a login
// start before dialling, for instance.
func (s *RuleSet) Empty() bool {
	if s == nil {
		return true
	}
	return len(s.allowAddrs) == 0 && len(s.denyAddrs) == 0 &&
		len(s.allowNames) == 0 && len(s.denyNames) == 0
}

// HasNameRules reports whether a player name could be refused.
func (s *RuleSet) HasNameRules() bool {
	if s == nil {
		return false
	}
	return len(s.allowNames) > 0 || len(s.denyNames) > 0
}

// AllowAddress decides whether an address may proceed.
func (s *RuleSet) AllowAddress(addr netip.Addr) Decision {
	if s == nil {
		return Decision{Allowed: true}
	}
	addr = addr.Unmap()

	// The allow list is checked first and wins, so an address on both lists is
	// allowed. That is the semantics the design settled on, and it has a sharp edge
	// worth stating where it is implemented: a deny entry inside an allowed range is
	// inert.
	if len(s.allowAddrs) > 0 {
		if contains(s.allowAddrs, addr) {
			return Decision{Allowed: true}
		}
		// With an allow list configured, anything not on it is refused. That is the
		// only reading of an allow list that means anything.
		return Decision{Allowed: false, Reason: "the address is not on the allow list"}
	}
	if contains(s.denyAddrs, addr) {
		return Decision{Allowed: false, Reason: "the address is on the deny list"}
	}
	return Decision{Allowed: true}
}

// AllowName decides whether a player name may join.
//
// Matching is case-insensitive, because Minecraft treats names that way for
// uniqueness: a case-sensitive rule would admit "notch" while the server considered
// it the same account as "Notch".
func (s *RuleSet) AllowName(name string) Decision {
	if s == nil {
		return Decision{Allowed: true}
	}
	key := strings.ToLower(name)

	if len(s.allowNames) > 0 {
		if _, ok := s.allowNames[key]; ok {
			return Decision{Allowed: true}
		}
		return Decision{Allowed: false, Reason: "the player name is not on the allow list"}
	}
	if _, ok := s.denyNames[key]; ok {
		return Decision{Allowed: false, Reason: "the player name is on the deny list"}
	}
	return Decision{Allowed: true}
}

// exemptFromLimits reports whether an allow rule covers an address, which exempts it
// from the rate and concurrency limits.
//
// Only the global list has this effect. A route-level allow list decides who may
// reach that route; it does not make an address trusted.
func (s *RuleSet) exemptFromLimits(addr netip.Addr) bool {
	if s == nil || len(s.allowAddrs) == 0 {
		return false
	}
	return contains(s.allowAddrs, addr.Unmap())
}

// Validate reports whether every entry can be parsed, without keeping the result.
//
// It is what a write path calls so that a bad rule is refused when it is saved rather
// than discovered when a player is refused.
func ValidateRules(rules Rules) error {
	_, err := CompileRules(rules)
	return err
}

func parsePrefixes(field string, values []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		// A bare address is a single-host prefix, which is the only reading of
		// "1.2.3.4" that makes sense in a list of ranges.
		if !strings.Contains(value, "/") {
			addr, err := netip.ParseAddr(value)
			if err != nil {
				return nil, fmt.Errorf("%s: %q is neither an IP address nor a CIDR block", field, raw)
			}
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a CIDR block", field, raw)
		}
		out = append(out, prefix.Masked())
	}
	return out, nil
}

func contains(prefixes []netip.Prefix, addr netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// nameSet folds names for case-insensitive lookup.
func nameSet(names []string) map[string]struct{} {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(names))
	for _, name := range names {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			continue
		}
		out[strings.ToLower(trimmed)] = struct{}{}
	}
	return out
}

// defaultDenyMessage is what a refused player is told when nothing is configured.
const defaultDenyMessage = "You are not allowed on this server."

// DefaultDenyMessage is the reason given to a refused player, exported so the panel
// and the configuration documentation can show the same default.
func DefaultDenyMessage() string { return defaultDenyMessage }
