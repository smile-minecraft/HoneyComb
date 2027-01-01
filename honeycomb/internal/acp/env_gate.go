package acp

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// Sentinel errors of the environment gate.
var (
	// ErrEnvBlocked reports an override that can never reach the provider.
	ErrEnvBlocked = errors.New("acp: environment override blocked")
	// ErrEnvGateL2 reports an L2 value that needs explicit confirmation.
	ErrEnvGateL2 = errors.New("acp: sensitive environment override needs confirmation")
)

// dangerousEnvNames change how the loader, shell or interpreter starts a
// process, so an override could inject code into the provider.
var dangerousEnvNames = map[string]bool{
	"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true, "LD_DEBUG": true,
	"LD_DEBUG_OUTPUT": true, "LD_DYNAMIC_WEAK": true, "LD_ORIGIN_PATH": true, "LD_PROFILE": true,
	"LD_SHOW_AUXV": true, "LD_USE_LOAD_BIAS": true,
	"PATH": true, "HOME": true, "SHELL": true, "IFS": true, "ENV": true, "BASH_ENV": true,
	"SHELLOPTS": true, "BASHOPTS": true, "PS4": true, "CDPATH": true, "FPATH": true, "ZDOTDIR": true,
	"NODE_OPTIONS": true, "NODE_PATH": true, "PYTHONPATH": true, "PYTHONSTARTUP": true,
	"PYTHONHOME": true, "PYTHONUSERBASE": true, "PERL5OPT": true, "PERL5LIB": true,
	"RUBYOPT": true, "RUBYLIB": true, "RUBYGEMS_GEMDEPS": true,
	"GIT_CONFIG": true, "GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_SYSTEM": true, "GIT_CONFIG_COUNT": true,
	"GIT_EXEC_PATH": true, "GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_TEMPLATE_DIR": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "CURL_CA_BUNDLE": true, "REQUESTS_CA_BUNDLE": true,
	"NODE_TLS_REJECT_UNAUTHORIZED": true, "TMPDIR": true, "TEMP": true, "TMP": true,
	"TERMINFO": true, "TERMINFO_DIRS": true, "MANPATH": true, "LOCPATH": true, "GCONV_PATH": true,
	"HOSTALIASES": true, "RES_OPTIONS": true,
}

// dangerousEnvPrefixes are the name prefixes the dynamic loader and the
// interpreters use to load code from the environment.
var dangerousEnvPrefixes = []string{"DYLD_", "LD_", "MALLOC_", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", "BASH_FUNC_", "PYTHON"}

// BlockedEnvName reports whether a variable can never be set by an override,
// whatever its declared sensitivity.
func BlockedEnvName(name string) bool {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return true
	}
	if dangerousEnvNames[upper] {
		return true
	}
	for _, prefix := range dangerousEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// EnvGate controls how declared overrides become the environment of a
// provider process.
type EnvGate struct {
	// AllowSensitive confirms L2 values: they stay on this computer and are
	// masked in read models, but a person still has to allow them.
	AllowSensitive bool
	// Secrets resolves the secret reference of an L3 variable.
	Secrets func(ref string) (string, error)
}

// GateEnvOverrides validates and resolves overrides into process values. L3
// variables are always blocked when their name is dangerous (DYLD_*,
// LD_PRELOAD and friends), and L2 variables need AllowSensitive.
func GateEnvOverrides(overrides protocol.EnvOverrides, gate EnvGate) (map[string]string, error) {
	if len(overrides) == 0 {
		return nil, nil
	}
	if err := overrides.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEnvBlocked, err)
	}
	names := make([]string, 0, len(overrides))
	for name := range overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make(map[string]string, len(names))
	for _, name := range names {
		if BlockedEnvName(name) {
			return nil, fmt.Errorf("%w: %s is a dangerous variable", ErrEnvBlocked, name)
		}
		override := overrides[name]
		switch overrides.EffectiveSensitivity(name) {
		case protocol.DataSensitivitySecret:
			if override.SecretRef == "" {
				return nil, fmt.Errorf("%w: %s is L3 and needs a secretRef", ErrEnvBlocked, name)
			}
			if gate.Secrets == nil {
				return nil, fmt.Errorf("%w: %s needs the secret store", ErrEnvBlocked, name)
			}
			value, err := gate.Secrets(override.SecretRef)
			if err != nil || value == "" {
				return nil, fmt.Errorf("%w: secret %q for %s is not available", ErrEnvBlocked, override.SecretRef, name)
			}
			out[name] = value
		case protocol.DataSensitivitySensitive:
			if !gate.AllowSensitive {
				return nil, fmt.Errorf("%w: %s is L2 and needs explicit confirmation", ErrEnvGateL2, name)
			}
			if override.Value != "" {
				out[name] = override.Value
			}
		default:
			if override.Value != "" {
				out[name] = override.Value
			}
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}
