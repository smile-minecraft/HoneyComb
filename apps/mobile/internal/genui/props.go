// Package genui holds the mobile companion's view of the declarative GenUI
// surfaces honeycombd serves. It reuses the protocol contract for validation
// and for the patch state machine, keeps the artifacts of one broker boot,
// aggregates the decision cards that need a human, and tracks the actions the
// operator raises on them.
//
// Nothing in this package renders and nothing here talks to the network: the
// views read the resolved artifacts, and internal/session carries the events
// and actions over the validated companion endpoint.
package genui

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

// ErrInvalidProps reports node props that do not decode into the mobile
// subset. The host validates props before it publishes an artifact, so this
// error only appears on a contract drift between the broker and the phone.
var ErrInvalidProps = errors.New("genui: invalid node props")

// Stack directions.
const (
	StackRow    = "row"
	StackColumn = "column"
)

// StackProps is the props contract of a stack node.
type StackProps struct {
	Direction string `json:"direction,omitempty"`
	Gap       int    `json:"gap,omitempty"`
	Align     string `json:"align,omitempty"`
}

// ListProps is the props contract of a list node.
type ListProps struct {
	Gap int `json:"gap,omitempty"`
}

// TableColumn is one column of a table node.
type TableColumn struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Align string `json:"align,omitempty"`
}

// TableRow is one row of a table node, keyed by column key.
type TableRow struct {
	Cells map[string]string `json:"cells"`
}

// TableProps is the props contract of a table node.
type TableProps struct {
	Columns []TableColumn `json:"columns,omitempty"`
	Rows    []TableRow    `json:"rows,omitempty"`
}

// BadgeProps is the props contract of a badge node.
type BadgeProps struct {
	Tone protocol.UITone `json:"tone,omitempty"`
}

// Button variants.
const (
	ButtonPrimary   = "primary"
	ButtonSecondary = "secondary"
	ButtonDanger    = "danger"
)

// ButtonProps is the props contract of a button node. Enabled defaults to true
// when the broker leaves the key out.
type ButtonProps struct {
	Variant string `json:"variant,omitempty"`
	Enabled bool   `json:"enabled"`
}

// FieldOption is one select option of a form field.
type FieldOption struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// Field is one form input.
type Field struct {
	Name        string        `json:"name"`
	Label       string        `json:"label,omitempty"`
	Kind        string        `json:"kind,omitempty"`
	Placeholder string        `json:"placeholder,omitempty"`
	Options     []FieldOption `json:"options,omitempty"`
	Required    bool          `json:"required,omitempty"`
	Value       string        `json:"value,omitempty"`
}

// Field kinds accepted inside a form node.
const (
	FieldText     = "text"
	FieldNumber   = "number"
	FieldSelect   = "select"
	FieldCheckbox = "checkbox"
)

// FormProps is the props contract of a form node.
type FormProps struct {
	Fields      []Field `json:"fields,omitempty"`
	SubmitLabel string  `json:"submitLabel,omitempty"`
}

// Titles is the submit label a form uses when the broker left it out.
const DefaultSubmitLabel = "Submit"

// decode reads one props object into dst and normalises the defaults the
// mobile subset relies on.
func decode(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidProps, err)
	}
	return nil
}

// DecodeStack decodes the props of a stack node.
func DecodeStack(node protocol.DeclarativeUINode) (StackProps, error) {
	var props StackProps
	if err := decode(node.Props, &props); err != nil {
		return StackProps{}, err
	}
	if props.Direction == "" {
		props.Direction = StackColumn
	}
	if props.Gap < 0 {
		props.Gap = 0
	}
	return props, nil
}

// DecodeList decodes the props of a list node.
func DecodeList(node protocol.DeclarativeUINode) (ListProps, error) {
	var props ListProps
	if err := decode(node.Props, &props); err != nil {
		return ListProps{}, err
	}
	if props.Gap < 0 {
		props.Gap = 0
	}
	return props, nil
}

// DecodeTable decodes the props of a table node.
func DecodeTable(node protocol.DeclarativeUINode) (TableProps, error) {
	var props TableProps
	if err := decode(node.Props, &props); err != nil {
		return TableProps{}, err
	}
	return props, nil
}

// DecodeBadge decodes the props of a badge node.
func DecodeBadge(node protocol.DeclarativeUINode) (BadgeProps, error) {
	var props BadgeProps
	if err := decode(node.Props, &props); err != nil {
		return BadgeProps{}, err
	}
	return props, nil
}

// DecodeButton decodes the props of a button node.
func DecodeButton(node protocol.DeclarativeUINode) (ButtonProps, error) {
	var raw struct {
		Variant string `json:"variant,omitempty"`
		Enabled *bool  `json:"enabled"`
	}
	if err := decode(node.Props, &raw); err != nil {
		return ButtonProps{}, err
	}
	props := ButtonProps{Variant: raw.Variant, Enabled: true}
	if raw.Enabled != nil {
		props.Enabled = *raw.Enabled
	}
	return props, nil
}

// DecodeForm decodes the props of a form node.
func DecodeForm(node protocol.DeclarativeUINode) (FormProps, error) {
	var props FormProps
	if err := decode(node.Props, &props); err != nil {
		return FormProps{}, err
	}
	if props.SubmitLabel == "" {
		props.SubmitLabel = DefaultSubmitLabel
	}
	for i := range props.Fields {
		if props.Fields[i].Kind == "" {
			props.Fields[i].Kind = FieldText
		}
	}
	return props, nil
}

// DecodeCallout decodes the props of a callout node.
func DecodeCallout(node protocol.DeclarativeUINode) (protocol.CalloutProps, error) {
	var props protocol.CalloutProps
	if err := decode(node.Props, &props); err != nil {
		return protocol.CalloutProps{}, err
	}
	return props, nil
}

// DecodeMetric decodes the props of a metric node.
func DecodeMetric(node protocol.DeclarativeUINode) (protocol.MetricProps, error) {
	var props protocol.MetricProps
	if err := decode(node.Props, &props); err != nil {
		return protocol.MetricProps{}, err
	}
	return props, nil
}

// DecodeProgress decodes the props of a progress node.
func DecodeProgress(node protocol.DeclarativeUINode) (protocol.ProgressProps, error) {
	var props protocol.ProgressProps
	if err := decode(node.Props, &props); err != nil {
		return protocol.ProgressProps{}, err
	}
	return props, nil
}

// DecodeApproval decodes the props of an approval node.
func DecodeApproval(node protocol.DeclarativeUINode) (protocol.ApprovalProps, error) {
	var props protocol.ApprovalProps
	if err := decode(node.Props, &props); err != nil {
		return protocol.ApprovalProps{}, err
	}
	return props, nil
}
