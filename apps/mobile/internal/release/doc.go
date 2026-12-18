// Package release holds the release pipeline guard rails of the companion
// client. It carries no production code: its tests read the repository
// GoReleaser configuration and assert that every module still ships its own
// statically linked binary.
package release
