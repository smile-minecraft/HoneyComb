package bot

import (
	"fmt"
	"strings"
)

// Domain identifies one of the three life domains a HoneyComb bot serves.
type Domain string

// The three domains, each with its own channel or topic on every adapter.
const (
	// DomainWork carries engineering and delivery work.
	DomainWork Domain = "work"
	// DomainLife carries personal and household work.
	DomainLife Domain = "life"
	// DomainStudy carries study and research work.
	DomainStudy Domain = "study"
)

// Domains lists the three domains in their canonical order.
func Domains() []Domain {
	return []Domain{DomainWork, DomainLife, DomainStudy}
}

// Valid reports whether d is one of the three domains.
func (d Domain) Valid() bool {
	switch d {
	case DomainWork, DomainLife, DomainStudy:
		return true
	default:
		return false
	}
}

// ParseDomain normalises a raw domain name and rejects anything else.
func ParseDomain(raw string) (Domain, error) {
	d := Domain(strings.ToLower(strings.TrimSpace(raw)))
	if !d.Valid() {
		return "", fmt.Errorf("%w: %q is not one of work, life, study", ErrInvalidDomain, raw)
	}
	return d, nil
}

// Label is the display name a topic or thread is created with for the domain.
func (d Domain) Label() string {
	switch d {
	case DomainWork:
		return "工作"
	case DomainLife:
		return "生活"
	case DomainStudy:
		return "學習"
	default:
		return string(d)
	}
}
