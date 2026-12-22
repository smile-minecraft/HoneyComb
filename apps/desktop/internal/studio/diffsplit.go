package studio

import "strings"

// fileDiffText is one file of a unified diff, split into the two sides the
// diff viewer compares. Both sides carry the hunk headers as plain context
// lines, so the viewer shows where in the file each hunk sits.
type fileDiffText struct {
	Old string
	New string
}

// splitUnifiedDiff splits the output of git diff into the hunks of each file,
// in the order git wrote them. Files without text hunks (binary files, mode
// changes) get empty sides.
func splitUnifiedDiff(diff string) []fileDiffText {
	var out []fileDiffText
	var before, after []string
	inFile, inHunk := false, false
	flush := func() {
		if inFile {
			out = append(out, fileDiffText{Old: strings.Join(before, "\n"), New: strings.Join(after, "\n")})
		}
		before, after = nil, nil
	}
	// Inside a hunk every line starts with one of four markers, so a removed
	// line that itself reads "--- a/x" is never mistaken for a header.
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			flush()
			inFile, inHunk = true, false
		case strings.HasPrefix(line, "@@ "):
			inHunk = true
			before = append(before, line)
			after = append(after, line)
		case !inHunk || line == "":
		case line[0] == '-':
			before = append(before, line[1:])
		case line[0] == '+':
			after = append(after, line[1:])
		case line[0] == ' ':
			before = append(before, line[1:])
			after = append(after, line[1:])
		}
	}
	flush()
	return out
}
