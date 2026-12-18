package pluginui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// commonPropKeys are the prop keys every node type accepts.
var commonPropKeys = []string{"token", "assetPath", "webviewPreview"}

// propKeysFor lists the props keys each node type understands: the common keys
// plus the type specific ones.
func propKeysFor(nodeType protocol.UINodeType) ([]string, bool) {
	switch nodeType {
	case protocol.UINodeStack:
		return append([]string{"direction", "gap", "align"}, commonPropKeys...), true
	case protocol.UINodeSplit:
		return append([]string{"orientation", "gap", "ratio"}, commonPropKeys...), true
	case protocol.UINodeList:
		return append([]string{"gap"}, commonPropKeys...), true
	case protocol.UINodeTable:
		return append([]string{"columns", "rows"}, commonPropKeys...), true
	case protocol.UINodeCodeView:
		return append([]string{"lines", "language", "wrap"}, commonPropKeys...), true
	case protocol.UINodeBadge:
		return append([]string{"tone"}, commonPropKeys...), true
	case protocol.UINodeButton:
		return append([]string{"variant", "enabled"}, commonPropKeys...), true
	case protocol.UINodeForm:
		return append([]string{"fields", "submitLabel"}, commonPropKeys...), true
	case protocol.UINodeHexCanvas:
		return append([]string{"tiles", "selectedWorkId"}, commonPropKeys...), true
	default:
		return nil, false
	}
}

// rawProps is the untrusted JSON form of a node's props.
type rawProps struct {
	Direction      string     `json:"direction"`
	Align          string     `json:"align"`
	Orientation    string     `json:"orientation"`
	Gap            int        `json:"gap"`
	Ratio          float64    `json:"ratio"`
	Wrap           bool       `json:"wrap"`
	Language       string     `json:"language"`
	Lines          []string   `json:"lines"`
	Columns        []Column   `json:"columns"`
	Rows           []TableRow `json:"rows"`
	Fields         []Field    `json:"fields"`
	SubmitLabel    string     `json:"submitLabel"`
	Variant        string     `json:"variant"`
	Enabled        *bool      `json:"enabled"`
	Tone           string     `json:"tone"`
	Tiles          []Tile     `json:"tiles"`
	SelectedWorkID string     `json:"selectedWorkId"`
	Token          string     `json:"token"`
	AssetPath      string     `json:"assetPath"`
	WebviewPreview string     `json:"webviewPreview"`
}

// parseProps validates and decodes one node's props for its node type.
func parseProps(nodeType protocol.UINodeType, raw json.RawMessage) (Props, error) {
	var props Props
	keys, known := propKeysFor(nodeType)
	if !known {
		return props, fmt.Errorf("%w: unknown node type %q", ErrInvalidProps, nodeType)
	}
	bag := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &bag); err != nil {
			return props, fmt.Errorf("%w: props must be a JSON object", ErrInvalidProps)
		}
	}
	allowed := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		allowed[strings.ToLower(key)] = struct{}{}
	}
	for key := range bag {
		lowered := strings.ToLower(strings.TrimSpace(key))
		for _, banned := range forbiddenPropsKeys {
			if lowered == banned {
				return props, fmt.Errorf("%w: props key %q is not allowed", ErrUnsafeProps, key)
			}
		}
		if _, ok := allowed[lowered]; !ok {
			return props, fmt.Errorf("%w: props key %q is not supported by %s nodes", ErrInvalidProps, key, nodeType)
		}
	}
	var decoded rawProps
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return props, fmt.Errorf("%w: %v", ErrInvalidProps, err)
		}
	}
	props = Props{
		Direction:      decoded.Direction,
		Align:          decoded.Align,
		Orientation:    decoded.Orientation,
		Gap:            decoded.Gap,
		Ratio:          decoded.Ratio,
		Wrap:           decoded.Wrap,
		Language:       decoded.Language,
		Lines:          append([]string(nil), decoded.Lines...),
		Columns:        append([]Column(nil), decoded.Columns...),
		Rows:           append([]TableRow(nil), decoded.Rows...),
		Fields:         append([]Field(nil), decoded.Fields...),
		SubmitLabel:    decoded.SubmitLabel,
		Variant:        decoded.Variant,
		Enabled:        true,
		Tone:           decoded.Tone,
		Tiles:          append([]Tile(nil), decoded.Tiles...),
		SelectedWorkID: decoded.SelectedWorkID,
		AssetPath:      decoded.AssetPath,
		WebviewPreview: decoded.WebviewPreview,
		Token:          decoded.Token,
	}
	if decoded.Enabled != nil {
		props.Enabled = *decoded.Enabled
	}
	if err := validateProps(nodeType, &props); err != nil {
		return Props{}, err
	}
	return props, nil
}

// validateProps enforces the per-type prop invariants and returns the defaults
// for omitted values.
func validateProps(nodeType protocol.UINodeType, props *Props) error {
	if err := ValidateAssetPath("props.assetPath", props.AssetPath); err != nil {
		return err
	}
	if err := ValidateAssetPath("props.webviewPreview", props.WebviewPreview); err != nil {
		return err
	}
	switch nodeType {
	case protocol.UINodeStack:
		if props.Direction == "" {
			props.Direction = "vertical"
		}
		switch props.Direction {
		case "vertical", "horizontal":
		default:
			return fmt.Errorf("%w: stack direction must be vertical or horizontal (got %q)", ErrInvalidProps, props.Direction)
		}
		if props.Align == "" {
			props.Align = "stretch"
		}
		switch props.Align {
		case "start", "center", "end", "stretch":
		default:
			return fmt.Errorf("%w: stack align must be start, center, end or stretch (got %q)", ErrInvalidProps, props.Align)
		}
		if props.Gap < 0 {
			return fmt.Errorf("%w: stack gap must not be negative", ErrInvalidProps)
		}
	case protocol.UINodeSplit:
		if props.Orientation == "" {
			props.Orientation = "horizontal"
		}
		switch props.Orientation {
		case "horizontal", "vertical":
		default:
			return fmt.Errorf("%w: split orientation must be horizontal or vertical (got %q)", ErrInvalidProps, props.Orientation)
		}
		if props.Ratio == 0 {
			props.Ratio = 0.5
		}
		if props.Ratio <= 0 || props.Ratio >= 1 {
			return fmt.Errorf("%w: split ratio must be between 0 and 1 exclusive", ErrInvalidProps)
		}
		if props.Gap < 0 {
			return fmt.Errorf("%w: split gap must not be negative", ErrInvalidProps)
		}
	case protocol.UINodeList:
		if props.Gap < 0 {
			return fmt.Errorf("%w: list gap must not be negative", ErrInvalidProps)
		}
	case protocol.UINodeTable:
		if len(props.Columns) == 0 {
			return fmt.Errorf("%w: a table node needs at least one column", ErrInvalidProps)
		}
		seen := map[string]struct{}{}
		keys := make([]string, 0, len(props.Columns))
		for i, column := range props.Columns {
			if strings.TrimSpace(column.Key) == "" {
				return fmt.Errorf("%w: table columns[%d] key is required", ErrInvalidProps, i)
			}
			if strings.TrimSpace(column.Title) == "" {
				return fmt.Errorf("%w: table columns[%d] title is required", ErrInvalidProps, i)
			}
			if _, dup := seen[column.Key]; dup {
				return fmt.Errorf("%w: duplicate table column key %q", ErrInvalidProps, column.Key)
			}
			seen[column.Key] = struct{}{}
			keys = append(keys, column.Key)
			switch column.Align {
			case "", "start", "center", "end":
			default:
				return fmt.Errorf("%w: table columns[%d] align %q is not supported", ErrInvalidProps, i, column.Align)
			}
			if err := safeText(fmt.Sprintf("props.columns[%d].title", i), column.Title); err != nil {
				return err
			}
		}
		for i, row := range props.Rows {
			for key := range row.Cells {
				if _, ok := seen[key]; !ok {
					return fmt.Errorf("%w: table rows[%d] has unknown column %q", ErrInvalidProps, i, key)
				}
			}
			for _, key := range keys {
				if err := safeText(fmt.Sprintf("props.rows[%d].cells.%s", i, key), row.Cells[key]); err != nil {
					return err
				}
			}
		}
	case protocol.UINodeCodeView:
		if len(props.Lines) == 0 {
			return fmt.Errorf("%w: a codeView node needs at least one line", ErrInvalidProps)
		}
		for i, line := range props.Lines {
			if err := safeText(fmt.Sprintf("props.lines[%d]", i), line); err != nil {
				return err
			}
		}
	case protocol.UINodeBadge:
		if props.Tone == "" {
			props.Tone = "neutral"
		}
		switch props.Tone {
		case "neutral", "accent", "info", "success", "danger":
		default:
			return fmt.Errorf("%w: badge tone %q is not supported", ErrInvalidProps, props.Tone)
		}
	case protocol.UINodeButton:
		if props.Variant == "" {
			props.Variant = "secondary"
		}
		switch props.Variant {
		case "primary", "secondary", "ghost", "danger":
		default:
			return fmt.Errorf("%w: button variant %q is not supported", ErrInvalidProps, props.Variant)
		}
	case protocol.UINodeForm:
		if len(props.Fields) == 0 {
			return fmt.Errorf("%w: a form node needs at least one field", ErrInvalidProps)
		}
		if props.SubmitLabel == "" {
			props.SubmitLabel = "Submit"
		}
		if err := safeText("props.submitLabel", props.SubmitLabel); err != nil {
			return err
		}
		names := map[string]struct{}{}
		for i := range props.Fields {
			field := &props.Fields[i]
			if strings.TrimSpace(field.Name) == "" {
				return fmt.Errorf("%w: form fields[%d] name is required", ErrInvalidProps, i)
			}
			if _, dup := names[field.Name]; dup {
				return fmt.Errorf("%w: duplicate form field name %q", ErrInvalidProps, field.Name)
			}
			names[field.Name] = struct{}{}
			if field.Kind == "" {
				field.Kind = FieldText
			}
			switch field.Kind {
			case FieldText, FieldNumber:
			case FieldSelect:
				if len(field.Options) == 0 {
					return fmt.Errorf("%w: form fields[%d] is a select without options", ErrInvalidProps, i)
				}
				seenValues := map[string]struct{}{}
				for j, option := range field.Options {
					if strings.TrimSpace(option.Value) == "" {
						return fmt.Errorf("%w: form fields[%d].options[%d] value is required", ErrInvalidProps, i, j)
					}
					if _, dup := seenValues[option.Value]; dup {
						return fmt.Errorf("%w: form fields[%d] has duplicate option %q", ErrInvalidProps, i, option.Value)
					}
					seenValues[option.Value] = struct{}{}
					if err := safeText(fmt.Sprintf("props.fields[%d].options[%d].label", i, j), option.Label); err != nil {
						return err
					}
				}
			case FieldCheckbox:
			default:
				return fmt.Errorf("%w: form fields[%d] kind %q is not supported", ErrInvalidProps, i, field.Kind)
			}
			if err := safeText(fmt.Sprintf("props.fields[%d].label", i), field.Label); err != nil {
				return err
			}
			if err := safeText(fmt.Sprintf("props.fields[%d].placeholder", i), field.Placeholder); err != nil {
				return err
			}
			if err := safeText(fmt.Sprintf("props.fields[%d].value", i), field.Value); err != nil {
				return err
			}
		}
	case protocol.UINodeHexCanvas:
		seenCoords := map[[2]int]struct{}{}
		for i := range props.Tiles {
			tile := &props.Tiles[i]
			coord := [2]int{tile.Q, tile.R}
			if _, dup := seenCoords[coord]; dup {
				return fmt.Errorf("%w: hexCanvas repeats tile coordinate (%d,%d)", ErrInvalidProps, tile.Q, tile.R)
			}
			seenCoords[coord] = struct{}{}
			if err := safeText(fmt.Sprintf("props.tiles[%d].label", i), tile.Label); err != nil {
				return err
			}
			if err := safeText(fmt.Sprintf("props.tiles[%d].workId", i), tile.WorkID); err != nil {
				return err
			}
		}
		if err := safeText("props.selectedWorkId", props.SelectedWorkID); err != nil {
			return err
		}
	default:
		return fmt.Errorf("%w: unknown node type %q", ErrInvalidProps, nodeType)
	}
	return nil
}
