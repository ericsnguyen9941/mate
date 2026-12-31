package harness

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/observability"
)

// Registry is the set of harnesses one binary launches. A kind is valid when
// it is registered; there is no other list. cmd/mate builds the registry
// from internal/harness/catalog and hands it down through each package's
// Deps, so a core test can register a harness of its own (plan section 3.4).
//
// The zero Registry has no harnesses: every Lookup and Parse fails, which is
// how a Deps that was never given one reports it.
type Registry struct {
	profiles map[Kind]Profile
	order    []Kind
	defaults map[AgentRole]Kind
}

// NewRegistry registers profiles in the order given, with the harness each
// role gets when nobody picks one. A duplicate kind, a profile with an empty
// or non-canonical kind, one of a retired kind, and a default that names an
// unregistered kind are refused.
func NewRegistry(defaults map[AgentRole]Kind, profiles ...Profile) (Registry, error) {
	r := Registry{profiles: map[Kind]Profile{}, defaults: map[AgentRole]Kind{}}
	for _, p := range profiles {
		k := p.Kind()
		if k == "" || Kind(strings.ToLower(strings.TrimSpace(string(k)))) != k {
			return Registry{}, fmt.Errorf("harness registry: kind %q is not lower-case and trimmed", k)
		}
		if slices.Contains(retired, k) {
			return Registry{}, fmt.Errorf("harness registry: kind %q is retired", k)
		}
		if _, dup := r.profiles[k]; dup {
			return Registry{}, fmt.Errorf("harness registry: kind %q registered twice", k)
		}
		r.profiles[k] = p
		r.order = append(r.order, k)
	}
	for role, k := range defaults {
		if _, ok := r.profiles[k]; !ok {
			return Registry{}, fmt.Errorf("harness registry: default %s harness %q is not registered", role, k)
		}
		r.defaults[role] = k
	}
	return r, nil
}

// Lookup is the profile of a registered kind. A retired one is refused with
// ErrRetired.
func (r Registry) Lookup(k Kind) (Profile, error) {
	if p, ok := r.profiles[k]; ok {
		return p, nil
	}
	if slices.Contains(retired, k) {
		return nil, observability.WrapError(observability.CodeUsage, "harness "+string(k), r.retiredError())
	}
	return nil, observability.NewError(observability.CodeUsage,
		fmt.Sprintf("no harness registered for kind %q (registered: %s)", k, r.list()))
}

// Screen is the screen profile of a registered kind: every read of an
// agent's pane goes through its source, and every verdict on it through its
// layout.
func (r Registry) Screen(k Kind) (ScreenProfile, error) {
	p, err := r.Lookup(k)
	if err != nil {
		return nil, err
	}
	return p.Screen(), nil
}

// Parse reads a kind as a person or a file spells it: case and surrounding
// space do not matter. Empty and unregistered kinds are refused. A retired
// kind is refused with ErrRetired and still returned, so a caller that only
// names what a file records can go on with it.
func (r Registry) Parse(s string) (Kind, error) {
	k := Kind(strings.ToLower(strings.TrimSpace(s)))
	if k == "" {
		return "", fmt.Errorf("harness kind: %w", ErrEmptyValue)
	}
	if slices.Contains(retired, k) {
		return k, fmt.Errorf("harness %s: %w", k, r.retiredError())
	}
	if _, ok := r.profiles[k]; !ok {
		return "", fmt.Errorf("harness kind %q: %w", s, ErrInvalidValue)
	}
	return k, nil
}

// Kinds are the registered kinds, in registration order.
func (r Registry) Kinds() []Kind { return append([]Kind(nil), r.order...) }

// EnvKeys are the variables every registered harness declares
// (Info().EnvKeys), in registration order: what a pane or a launch may
// carry besides mate's identity keys.
func (r Registry) EnvKeys() []string {
	var keys []string
	for _, k := range r.order {
		for _, key := range r.profiles[k].Info().EnvKeys {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// Default is the harness a role gets when neither the caller nor the
// workspace picked one.
func (r Registry) Default(role AgentRole) (Kind, error) {
	if k, ok := r.defaults[role]; ok {
		return k, nil
	}
	return "", observability.NewError(observability.CodeUsage,
		fmt.Sprintf("no default harness for the %s role (registered: %s)", role, r.list()))
}

// retiredError says a harness is gone and names the ones there are.
func (r Registry) retiredError() error {
	return fmt.Errorf("%w; use one of: %s", ErrRetired, r.list())
}

func (r Registry) list() string {
	if len(r.order) == 0 {
		return "none"
	}
	names := make([]string, len(r.order))
	for i, k := range r.order {
		names[i] = string(k)
	}
	return strings.Join(names, ", ")
}
