package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ErrUnsupportedConfigField reports a settings field the config schema cannot
// describe, for example a slice where a map-keyed collection is required.
var ErrUnsupportedConfigField = errors.New("protocol: unsupported config field")

// ConfigTag is the struct tag key that carries the config schema metadata of a
// settings struct.
const ConfigTag = "hc"

// CallerScope names the class of caller a control plane request comes from. The
// daemon authorises a request by scope instead of by connection: a paired phone
// and the studio on this computer may both read the config schema, while only
// the local surfaces may write to it.
type CallerScope string

const (
	// CallerScopeLocalStudio is the desktop studio on this computer.
	CallerScopeLocalStudio CallerScope = "local-studio"
	// CallerScopeLocalCLI is the command line tool on this computer.
	CallerScopeLocalCLI CallerScope = "local-cli"
	// CallerScopeLocalLeadAgent is the L2 project lead agent acting inside one
	// of its sessions.
	CallerScopeLocalLeadAgent CallerScope = "local-lead-agent"
	// CallerScopePairedMobile is a paired phone.
	CallerScopePairedMobile CallerScope = "paired-mobile"
)

var callerScopes = newEnumSet("kind",
	CallerScopeLocalStudio, CallerScopeLocalCLI, CallerScopeLocalLeadAgent, CallerScopePairedMobile)

// CallerScopeValues returns every defined caller scope.
func CallerScopeValues() []CallerScope { return callerScopes.Values() }

// IsValid reports whether s is a defined caller scope.
func (s CallerScope) IsValid() bool { return callerScopes.IsValid(s) }

// Validate returns a *ValidationError when s is not a defined caller scope.
func (s CallerScope) Validate() error { return callerScopes.Validate(s) }

// Local reports whether the scope is one of the surfaces on this computer. A
// paired device is the only scope that is not local, and it never writes the
// config of this computer.
func (s CallerScope) Local() bool {
	switch s {
	case CallerScopeLocalStudio, CallerScopeLocalCLI, CallerScopeLocalLeadAgent:
		return true
	default:
		return false
	}
}

// ConfigOrigin identifies who made a config change. Every config.changed event
// carries it, so a client that receives a change knows whether it caused it and
// whether another window, the CLI or a lead agent did.
type ConfigOrigin struct {
	// Kind is the class of caller that made the change.
	Kind CallerScope `json:"kind"`
	// ClientID identifies the client instance, for example one studio window or
	// one paired device.
	ClientID string `json:"clientId"`
	// SessionID identifies the session a lead agent acted in. It is required
	// for every origin, so a change a lead made is always traceable to the
	// session that made it.
	SessionID string `json:"sessionId"`
}

// Validate returns a *ValidationError describing every invalid origin field.
func (o ConfigOrigin) Validate() error {
	var v ValidationError
	v.absorb("kind", o.Kind.Validate())
	requireField(&v, "clientId", o.ClientID)
	requireField(&v, "sessionId", o.SessionID)
	if strings.ContainsAny(o.ClientID, " \t\r\n") {
		v.add("clientId", "must not contain whitespace")
	}
	if strings.ContainsAny(o.SessionID, " \t\r\n") {
		v.add("sessionId", "must not contain whitespace")
	}
	return v.err()
}

// ConfigFieldType is the JSON type a config field carries.
type ConfigFieldType string

const (
	// ConfigFieldString is a free form string.
	ConfigFieldString ConfigFieldType = "string"
	// ConfigFieldInt is a whole number.
	ConfigFieldInt ConfigFieldType = "integer"
	// ConfigFieldFloat is a decimal number.
	ConfigFieldFloat ConfigFieldType = "number"
	// ConfigFieldBool is true or false.
	ConfigFieldBool ConfigFieldType = "boolean"
	// ConfigFieldEnum is a string from a closed set.
	ConfigFieldEnum ConfigFieldType = "enum"
	// ConfigFieldObject is a nested settings struct.
	ConfigFieldObject ConfigFieldType = "object"
	// ConfigFieldCollection is a map-keyed collection of nested values. The
	// collection is keyed by an identifier rather than a list, so a patch names
	// one entry instead of an index, and reordering or removing an entry never
	// moves another one.
	ConfigFieldCollection ConfigFieldType = "collection"
)

var configFieldTypes = newEnumSet("type",
	ConfigFieldString, ConfigFieldInt, ConfigFieldFloat, ConfigFieldBool,
	ConfigFieldEnum, ConfigFieldObject, ConfigFieldCollection)

// ConfigFieldTypeValues returns every defined config field type.
func ConfigFieldTypeValues() []ConfigFieldType { return configFieldTypes.Values() }

// IsValid reports whether t is a defined config field type.
func (t ConfigFieldType) IsValid() bool { return configFieldTypes.IsValid(t) }

// Validate returns a *ValidationError when t is not a defined field type.
func (t ConfigFieldType) Validate() error { return configFieldTypes.Validate(t) }

// ConfigField describes one field of the config schema, together with the
// bounds and validation metadata a settings screen needs to validate a value
// before it sends a patch.
type ConfigField struct {
	// Path is the dot separated path of the field inside the config.
	Path string `json:"path"`
	// Name is the JSON name of the field inside its parent.
	Name string `json:"name"`
	// Type is the JSON type of the value.
	Type ConfigFieldType `json:"type"`
	// Description is the one sentence a settings screen shows under the field.
	Description string `json:"description,omitempty"`
	// Required reports that the field must carry a value.
	Required bool `json:"required,omitempty"`
	// ReadOnly reports that a client may read the field but never patch it,
	// for example a value the daemon derives from the machine it runs on.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Secret reports that the value is a credential the secret store holds. A
	// secret field never carries a value in a read model.
	Secret bool `json:"secret,omitempty"`
	// Sensitivity is the data level of the value: L1 may be shown, L2 stays on
	// this computer and is masked in read models, L3 is a credential.
	Sensitivity DataSensitivity `json:"sensitivity,omitempty"`
	// Minimum and Maximum bound a numeric field.
	Minimum *float64 `json:"minimum,omitempty"`
	Maximum *float64 `json:"maximum,omitempty"`
	// MaxLength bounds a string field in characters.
	MaxLength int `json:"maxLength,omitempty"`
	// Pattern is the regular expression a string field has to match.
	Pattern string `json:"pattern,omitempty"`
	// Enum lists the accepted values of an enum field, in a stable order.
	Enum []string `json:"enum,omitempty"`
	// Default is the JSON value the daemon uses when the field is unset.
	Default json.RawMessage `json:"default,omitempty"`
	// Keyed reports that a collection field is a map keyed by identifier.
	Keyed bool `json:"keyed,omitempty"`
	// ValueType is the JSON type of one value of a collection field.
	ValueType ConfigFieldType `json:"valueType,omitempty"`
	// Fields are the nested fields of an object, or of the values of a
	// collection.
	Fields []ConfigField `json:"fields,omitempty"`
	// WriteScopes names the caller scopes allowed to patch the field. It is
	// empty when every local scope may patch it.
	WriteScopes []CallerScope `json:"writeScopes,omitempty"`
}

// Validate returns a *ValidationError describing every invalid schema field.
func (f ConfigField) Validate() error {
	var v ValidationError
	requireField(&v, "path", f.Path)
	requireField(&v, "name", f.Name)
	v.absorb("type", f.Type.Validate())
	if f.Sensitivity != "" {
		v.absorb("sensitivity", f.Sensitivity.Validate())
	}
	if f.Secret && f.Sensitivity != "" && f.Sensitivity != DataSensitivitySecret {
		v.add("sensitivity", fmt.Sprintf("must be %s when the field is a secret (got %s)",
			DataSensitivitySecret, f.Sensitivity))
	}
	if f.Minimum != nil && f.Maximum != nil && *f.Minimum > *f.Maximum {
		v.add("minimum", fmt.Sprintf("must not exceed maximum (%g > %g)", *f.Minimum, *f.Maximum))
	}
	numeric := f.Type == ConfigFieldInt || f.Type == ConfigFieldFloat
	textual := f.Type == ConfigFieldString || f.Type == ConfigFieldEnum
	if (f.Minimum != nil || f.Maximum != nil) && !numeric {
		v.add("minimum", fmt.Sprintf("is only for a numeric field (got %s)", f.Type))
	}
	if f.MaxLength != 0 && !textual {
		v.add("maxLength", fmt.Sprintf("is only for a string field (got %s)", f.Type))
	}
	if f.Pattern != "" && !textual {
		v.add("pattern", fmt.Sprintf("is only for a string field (got %s)", f.Type))
	}
	if len(f.Enum) != 0 && f.Type != ConfigFieldEnum {
		v.add("enum", fmt.Sprintf("is only for an %s field (got %s)", ConfigFieldEnum, f.Type))
	}
	switch f.Type {
	case ConfigFieldEnum:
		if len(f.Enum) == 0 {
			v.add("enum", fmt.Sprintf("is required for an %s field", ConfigFieldEnum))
		}
	case ConfigFieldObject:
		if len(f.Fields) == 0 {
			v.add("fields", fmt.Sprintf("is required for an %s field", ConfigFieldObject))
		}
	case ConfigFieldCollection:
		if !f.Keyed {
			v.add("keyed", fmt.Sprintf("must be true: a %s field is keyed by identifier", ConfigFieldCollection))
		}
		if f.ValueType == "" {
			v.add("valueType", fmt.Sprintf("is required for an %s field", ConfigFieldCollection))
		} else {
			v.absorb("valueType", f.ValueType.Validate())
		}
	}
	if len(f.Enum) > 0 {
		seen := make(map[string]struct{}, len(f.Enum))
		for i, value := range f.Enum {
			if strings.TrimSpace(value) == "" {
				v.add(fmt.Sprintf("enum[%d]", i), "must not be empty")
				continue
			}
			if _, duplicate := seen[value]; duplicate {
				v.add(fmt.Sprintf("enum[%d]", i), fmt.Sprintf("duplicate value %q", value))
				continue
			}
			seen[value] = struct{}{}
		}
	}
	if f.Pattern != "" {
		if _, err := regexp.Compile(f.Pattern); err != nil {
			v.add("pattern", fmt.Sprintf("must be a valid regular expression: %v", err))
		}
	}
	if f.MaxLength < 0 {
		v.add("maxLength", "must not be negative")
	}
	if len(f.Default) > 0 {
		requireJSON(&v, "default", f.Default)
	}
	for _, scope := range f.WriteScopes {
		v.absorb("writeScopes", scope.Validate())
	}
	seenFields := make(map[string]struct{}, len(f.Fields))
	for i, child := range f.Fields {
		prefix := fmt.Sprintf("fields[%d]", i)
		v.absorb(prefix, child.Validate())
		if child.Path != "" && !strings.HasPrefix(child.Path, f.Path+".") {
			v.add(prefix+".path", fmt.Sprintf("must live under %q", f.Path))
		}
		if _, duplicate := seenFields[child.Path]; duplicate {
			v.add(prefix+".path", fmt.Sprintf("duplicate field path %q", child.Path))
			continue
		}
		seenFields[child.Path] = struct{}{}
	}
	return v.err()
}

// WritableBy reports whether a caller scope may patch the field. A field with
// no declared write scopes may be patched by every local scope; a paired device
// never writes the config of this computer, whatever the field declares.
func (f ConfigField) WritableBy(scope CallerScope) bool {
	if !scope.Local() {
		return false
	}
	if len(f.WriteScopes) == 0 {
		return true
	}
	for _, allowed := range f.WriteScopes {
		if allowed == scope {
			return true
		}
	}
	return false
}

// ConfigSchema is the config.schema document the daemon derives from its own
// settings struct by reflection. It is the single description of the config: a
// settings screen renders it, a CLI validates against it, and a patch is refused
// when it does not match it.
type ConfigSchema struct {
	// Name identifies the settings struct the schema describes, for example
	// honeycomb.config.
	Name string `json:"name"`
	// Fields are the top level fields, in declaration order.
	Fields []ConfigField `json:"fields"`
}

// Validate returns a *ValidationError describing every invalid schema field.
func (s ConfigSchema) Validate() error {
	var v ValidationError
	requireField(&v, "name", s.Name)
	seen := make(map[string]struct{}, len(s.Fields))
	for i, field := range s.Fields {
		prefix := fmt.Sprintf("fields[%d]", i)
		v.absorb(prefix, field.Validate())
		if _, duplicate := seen[field.Path]; duplicate {
			v.add(prefix+".path", fmt.Sprintf("duplicate field path %q", field.Path))
			continue
		}
		seen[field.Path] = struct{}{}
		if strings.HasPrefix(field.Path, ".") || strings.HasSuffix(field.Path, ".") || strings.Contains(field.Path, "..") {
			v.add(prefix+".path", fmt.Sprintf("must be a clean dot separated path (got %q)", field.Path))
		}
	}
	return v.err()
}

// Field returns the schema field at one dot separated path.
func (s ConfigSchema) Field(path string) (ConfigField, bool) {
	var walk func(fields []ConfigField) (ConfigField, bool)
	walk = func(fields []ConfigField) (ConfigField, bool) {
		for _, field := range fields {
			if field.Path == path {
				return field, true
			}
			if nested, ok := walk(field.Fields); ok {
				return nested, true
			}
		}
		return ConfigField{}, false
	}
	return walk(s.Fields)
}

// ValidateValue checks one raw JSON value against the field at path: the type
// has to match, numeric bounds and string limits have to hold, an enum value has
// to be one of the declared ones and a collection has to be a JSON object keyed
// by identifier.
func (s ConfigSchema) ValidateValue(path string, value json.RawMessage) error {
	field, ok := s.Field(path)
	if !ok {
		return fmt.Errorf("protocol: config field %q is not in the schema", path)
	}
	if field.ReadOnly {
		return fmt.Errorf("protocol: config field %q is read only", path)
	}
	var v ValidationError
	validateConfigValue(&v, field, value)
	return v.err()
}

// validateConfigValue checks one raw JSON value against a field, recursing into
// an object and into the values of a collection.
func validateConfigValue(v *ValidationError, field ConfigField, value json.RawMessage) {
	trimmed := strings.TrimSpace(string(value))
	if trimmed == "" {
		v.add(field.Path, "is required")
		return
	}
	switch field.Type {
	case ConfigFieldString, ConfigFieldEnum:
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			v.add(field.Path, fmt.Sprintf("must be a JSON string (got %s)", trimmed))
			return
		}
		if field.Type == ConfigFieldEnum && !containsString(field.Enum, text) {
			v.add(field.Path, fmt.Sprintf("must be one of [%s] (got %q)", strings.Join(field.Enum, ", "), text))
		}
		if field.MaxLength > 0 && len([]rune(text)) > field.MaxLength {
			v.add(field.Path, fmt.Sprintf("must be at most %d characters (got %d)", field.MaxLength, len([]rune(text))))
		}
		if field.Pattern != "" {
			pattern, err := regexp.Compile(field.Pattern)
			if err != nil {
				v.add(field.Path, fmt.Sprintf("has an invalid pattern: %v", err))
				return
			}
			if !pattern.MatchString(text) {
				v.add(field.Path, fmt.Sprintf("must match %q (got %q)", field.Pattern, text))
			}
		}
	case ConfigFieldInt:
		var number json.Number
		if err := json.Unmarshal(value, &number); err != nil {
			v.add(field.Path, fmt.Sprintf("must be a JSON number (got %s)", trimmed))
			return
		}
		parsed, err := number.Int64()
		if err != nil {
			v.add(field.Path, fmt.Sprintf("must be a whole number (got %s)", trimmed))
			return
		}
		checkConfigBounds(v, field, float64(parsed))
	case ConfigFieldFloat:
		var parsed float64
		if err := json.Unmarshal(value, &parsed); err != nil {
			v.add(field.Path, fmt.Sprintf("must be a JSON number (got %s)", trimmed))
			return
		}
		checkConfigBounds(v, field, parsed)
	case ConfigFieldBool:
		var flag bool
		if err := json.Unmarshal(value, &flag); err != nil {
			v.add(field.Path, fmt.Sprintf("must be true or false (got %s)", trimmed))
		}
	case ConfigFieldObject:
		var object map[string]json.RawMessage
		if err := json.Unmarshal(value, &object); err != nil {
			v.add(field.Path, fmt.Sprintf("must be a JSON object (got %s)", trimmed))
			return
		}
		validateConfigChildren(v, field, object)
	case ConfigFieldCollection:
		var entries map[string]json.RawMessage
		if err := json.Unmarshal(value, &entries); err != nil {
			v.add(field.Path, fmt.Sprintf("must be a JSON object keyed by identifier (got %s)", trimmed))
			return
		}
		keys := make([]string, 0, len(entries))
		for key := range entries {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if strings.TrimSpace(key) == "" {
				v.add(field.Path, "must not contain an empty identifier")
				continue
			}
			validateConfigValue(v, configEntryField(field, key), entries[key])
		}
	default:
		v.add(field.Path, fmt.Sprintf("has unsupported type %q", field.Type))
	}
}

// validateConfigChildren checks the named fields of an object value, so a patch
// that sets a field the schema does not describe is refused instead of stored
// and ignored.
func validateConfigChildren(v *ValidationError, field ConfigField, object map[string]json.RawMessage) {
	byName := make(map[string]ConfigField, len(field.Fields))
	for _, child := range field.Fields {
		byName[child.Name] = child
	}
	names := make([]string, 0, len(object))
	for name := range object {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		child, known := byName[name]
		if !known {
			v.add(field.Path+"."+name, "is not a field of this config")
			continue
		}
		validateConfigValue(v, child, object[name])
	}
}

// checkConfigBounds records a violation when a number falls outside the bounds
// the field declares.
func checkConfigBounds(v *ValidationError, field ConfigField, value float64) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		v.add(field.Path, fmt.Sprintf("must be a finite number (got %g)", value))
		return
	}
	if field.Minimum != nil && value < *field.Minimum {
		v.add(field.Path, fmt.Sprintf("must be at least %g (got %g)", *field.Minimum, value))
	}
	if field.Maximum != nil && value > *field.Maximum {
		v.add(field.Path, fmt.Sprintf("must be at most %g (got %g)", *field.Maximum, value))
	}
}

// containsString reports whether values holds value.
func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

// ReflectConfigSchema derives the config.schema document from a settings
// struct: field names come from the json tag, bounds, enums, defaults and write
// scopes from the hc tag. A field the schema cannot describe - a slice where a
// map-keyed collection is required, a pointer, a channel - is an error instead
// of a silently missing setting, so a settings struct can never drift away from
// the schema a client renders.
func ReflectConfigSchema(name string, value any) (ConfigSchema, error) {
	schema := ConfigSchema{Name: strings.TrimSpace(name)}
	if schema.Name == "" {
		return ConfigSchema{}, fmt.Errorf("protocol: config schema name is required")
	}
	if value == nil {
		return ConfigSchema{}, fmt.Errorf("protocol: config schema %q needs a settings struct", schema.Name)
	}
	fields, err := reflectConfigFields(reflect.TypeOf(value), "")
	if err != nil {
		return ConfigSchema{}, err
	}
	schema.Fields = fields
	if err := schema.Validate(); err != nil {
		return ConfigSchema{}, err
	}
	return schema, nil
}

// reflectConfigFields describes every exported settings field of one struct
// type, in declaration order.
func reflectConfigFields(typ reflect.Type, prefix string) ([]ConfigField, error) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return nil, fmt.Errorf("%w: %s is not a struct", ErrUnsupportedConfigField, typ)
	}
	out := make([]ConfigField, 0, typ.NumField())
	for i := 0; i < typ.NumField(); i++ {
		structField := typ.Field(i)
		if !structField.IsExported() {
			continue
		}
		name, skip := configJSONName(structField)
		if skip {
			continue
		}
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		field, err := reflectConfigField(structField, name, path)
		if err != nil {
			return nil, err
		}
		out = append(out, field)
	}
	return out, nil
}

// configJSONName returns the JSON name of a settings field and whether it is
// skipped, following the json tag: "-" skips a field, an explicit name wins and
// a tag without a name falls back to the Go field name.
func configJSONName(field reflect.StructField) (name string, skip bool) {
	tag, tagged := field.Tag.Lookup("json")
	if tag == "-" {
		return "", true
	}
	if tagged {
		name = strings.Split(tag, ",")[0]
	}
	if name == "" {
		name = field.Name
	}
	return name, false
}

// reflectConfigField describes one settings field.
func reflectConfigField(structField reflect.StructField, name, path string) (ConfigField, error) {
	spec, err := parseConfigTag(structField.Tag.Get(ConfigTag))
	if err != nil {
		return ConfigField{}, fmt.Errorf("%w: field %q: %v", ErrUnsupportedConfigField, path, err)
	}
	field := ConfigField{
		Path:        path,
		Name:        name,
		Description: spec.description,
		Required:    spec.required,
		ReadOnly:    spec.readOnly,
		Secret:      spec.secret,
		Sensitivity: spec.sensitivity,
		Minimum:     spec.minimum,
		Maximum:     spec.maximum,
		MaxLength:   spec.maxLength,
		Pattern:     spec.pattern,
		Enum:        spec.enum,
		Default:     spec.def,
		WriteScopes: spec.writeScopes,
	}
	if field.Secret && field.Sensitivity == "" {
		field.Sensitivity = DataSensitivitySecret
	}
	typ := structField.Type
	switch typ.Kind() {
	case reflect.String:
		if len(spec.enum) > 0 {
			field.Type = ConfigFieldEnum
		} else {
			field.Type = ConfigFieldString
		}
		if spec.minimum != nil || spec.maximum != nil {
			return ConfigField{}, fmt.Errorf("%w: field %q: min and max are for a numeric field", ErrUnsupportedConfigField, path)
		}
	case reflect.Bool:
		field.Type = ConfigFieldBool
		if len(spec.enum) > 0 {
			return ConfigField{}, fmt.Errorf("%w: field %q: enum is for a string field", ErrUnsupportedConfigField, path)
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		field.Type = ConfigFieldInt
		if len(spec.enum) > 0 {
			return ConfigField{}, fmt.Errorf("%w: field %q: enum is for a string field", ErrUnsupportedConfigField, path)
		}
	case reflect.Float32, reflect.Float64:
		field.Type = ConfigFieldFloat
		if len(spec.enum) > 0 {
			return ConfigField{}, fmt.Errorf("%w: field %q: enum is for a string field", ErrUnsupportedConfigField, path)
		}
	case reflect.Map:
		if typ.Key().Kind() != reflect.String {
			return ConfigField{}, fmt.Errorf("%w: field %q: a collection must be keyed by string", ErrUnsupportedConfigField, path)
		}
		valueType, nested, err := reflectConfigValue(typ.Elem(), path)
		if err != nil {
			return ConfigField{}, err
		}
		field.Type = ConfigFieldCollection
		field.Keyed = true
		field.ValueType = valueType
		field.Fields = nested
		if spec.minimum != nil || spec.maximum != nil || spec.maxLength != 0 || spec.pattern != "" || len(spec.enum) > 0 {
			return ConfigField{}, fmt.Errorf("%w: field %q: bounds belong on the values of a collection, not on the collection", ErrUnsupportedConfigField, path)
		}
	case reflect.Struct:
		nested, err := reflectConfigFields(typ, path)
		if err != nil {
			return ConfigField{}, err
		}
		if len(nested) == 0 {
			return ConfigField{}, fmt.Errorf("%w: field %q: an object field has no settings", ErrUnsupportedConfigField, path)
		}
		field.Type = ConfigFieldObject
		field.Fields = nested
	case reflect.Slice, reflect.Array:
		return ConfigField{}, fmt.Errorf("%w: field %q: a collection must be map-keyed, not a list", ErrUnsupportedConfigField, path)
	default:
		return ConfigField{}, fmt.Errorf("%w: field %q: %s cannot be described", ErrUnsupportedConfigField, path, typ)
	}
	return field, nil
}

// reflectConfigValue describes the value type of a map-keyed collection.
func reflectConfigValue(typ reflect.Type, path string) (ConfigFieldType, []ConfigField, error) {
	for typ.Kind() == reflect.Pointer {
		return "", nil, fmt.Errorf("%w: field %q: a collection value must not be a pointer", ErrUnsupportedConfigField, path)
	}
	switch typ.Kind() {
	case reflect.String:
		return ConfigFieldString, nil, nil
	case reflect.Bool:
		return ConfigFieldBool, nil, nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return ConfigFieldInt, nil, nil
	case reflect.Float32, reflect.Float64:
		return ConfigFieldFloat, nil, nil
	case reflect.Struct:
		nested, err := reflectConfigFields(typ, path)
		if err != nil {
			return "", nil, err
		}
		if len(nested) == 0 {
			return "", nil, fmt.Errorf("%w: field %q: a collection value has no settings", ErrUnsupportedConfigField, path)
		}
		return ConfigFieldObject, nested, nil
	default:
		return "", nil, fmt.Errorf("%w: field %q: a collection of %s cannot be described", ErrUnsupportedConfigField, path, typ)
	}
}

// configTagSpec is the metadata one hc struct tag carries.
type configTagSpec struct {
	description string
	required    bool
	readOnly    bool
	secret      bool
	sensitivity DataSensitivity
	minimum     *float64
	maximum     *float64
	maxLength   int
	pattern     string
	enum        []string
	def         json.RawMessage
	writeScopes []CallerScope
}

// parseConfigTag parses the hc tag metadata: "key=value" pairs and bare flags,
// separated by semicolons, so a description may contain a comma.
func parseConfigTag(raw string) (configTagSpec, error) {
	var spec configTagSpec
	if strings.TrimSpace(raw) == "" {
		return spec, nil
	}
	for _, part := range strings.Split(raw, ";") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		key, value, hasValue := strings.Cut(entry, "=")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "desc":
			spec.description = value
		case "required":
			spec.required = true
		case "readonly":
			spec.readOnly = true
		case "secret":
			spec.secret = true
		case "sensitivity":
			spec.sensitivity = DataSensitivity(value)
			if err := spec.sensitivity.Validate(); err != nil {
				return spec, fmt.Errorf("sensitivity %q is not a data level", value)
			}
		case "min", "max":
			if !hasValue {
				return spec, fmt.Errorf("%s needs a value", key)
			}
			number, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
				return spec, fmt.Errorf("%s %q is not a finite number", key, value)
			}
			bound := number
			if key == "min" {
				spec.minimum = &bound
			} else {
				spec.maximum = &bound
			}
		case "maxlen":
			length, err := strconv.Atoi(value)
			if err != nil || length <= 0 {
				return spec, fmt.Errorf("maxlen %q is not a positive number", value)
			}
			spec.maxLength = length
		case "pattern":
			if value == "" {
				return spec, fmt.Errorf("pattern needs a value")
			}
			spec.pattern = value
		case "enum":
			for _, option := range strings.Split(value, "|") {
				option = strings.TrimSpace(option)
				if option == "" {
					continue
				}
				spec.enum = append(spec.enum, option)
			}
			if len(spec.enum) == 0 {
				return spec, fmt.Errorf("enum needs at least one value")
			}
		case "default":
			if !hasValue || value == "" {
				return spec, fmt.Errorf("default needs a value")
			}
			spec.def = json.RawMessage(value)
			if !json.Valid(spec.def) {
				quoted, err := json.Marshal(value)
				if err != nil {
					return spec, fmt.Errorf("default %q cannot be encoded", value)
				}
				spec.def = quoted
			}
		case "scopes":
			for _, raw := range strings.Split(value, "|") {
				scope := CallerScope(strings.TrimSpace(raw))
				if scope == "" {
					continue
				}
				if err := scope.Validate(); err != nil {
					return spec, fmt.Errorf("scope %q is not a caller scope", scope)
				}
				spec.writeScopes = append(spec.writeScopes, scope)
			}
			if len(spec.writeScopes) == 0 {
				return spec, fmt.Errorf("scopes needs at least one scope")
			}
		default:
			return spec, fmt.Errorf("unknown tag key %q", key)
		}
	}
	return spec, nil
}

// ConfigMutationOp is what one mutation does to one config entry.
type ConfigMutationOp string

const (
	// ConfigMutationSet writes a value, creating the entry of a collection when
	// it does not exist yet.
	ConfigMutationSet ConfigMutationOp = "set"
	// ConfigMutationRemove deletes the entry of a collection.
	ConfigMutationRemove ConfigMutationOp = "remove"
)

var configMutationOps = newEnumSet("op", ConfigMutationSet, ConfigMutationRemove)

// ConfigMutationOpValues returns every defined mutation operation.
func ConfigMutationOpValues() []ConfigMutationOp { return configMutationOps.Values() }

// IsValid reports whether op is a defined mutation operation.
func (op ConfigMutationOp) IsValid() bool { return configMutationOps.IsValid(op) }

// Validate returns a *ValidationError when op is not a defined operation.
func (op ConfigMutationOp) Validate() error { return configMutationOps.Validate(op) }

// ConfigMutation is one change inside a patch. A map-keyed collection takes a
// Key naming the entry, so a patch addresses one entry by identifier instead of
// by position, and a rejected patch can never leave a client indexing the wrong
// entry.
type ConfigMutation struct {
	// Path is the dot separated config path the mutation changes.
	Path string `json:"path"`
	// Key names the entry when Path is a map-keyed collection.
	Key string `json:"key,omitempty"`
	// Op is what the mutation does.
	Op ConfigMutationOp `json:"op"`
	// Value is the new value of a set mutation.
	Value json.RawMessage `json:"value,omitempty"`
}

// Validate returns a *ValidationError describing every invalid mutation field.
func (m ConfigMutation) Validate() error {
	var v ValidationError
	requireField(&v, "path", m.Path)
	v.absorb("op", m.Op.Validate())
	if strings.HasPrefix(m.Path, ".") || strings.HasSuffix(m.Path, ".") || strings.Contains(m.Path, "..") {
		v.add("path", fmt.Sprintf("must be a clean dot separated path (got %q)", m.Path))
	}
	if strings.ContainsAny(m.Key, " \t\r\n") {
		v.add("key", "must not contain whitespace")
	}
	switch m.Op {
	case ConfigMutationSet:
		if len(strings.TrimSpace(string(m.Value))) == 0 {
			v.add("value", "is required for a set mutation")
		} else {
			requireJSON(&v, "value", m.Value)
		}
	case ConfigMutationRemove:
		if len(strings.TrimSpace(string(m.Value))) != 0 {
			v.add("value", "must be empty for a remove mutation")
		}
		if strings.TrimSpace(m.Key) == "" {
			v.add("key", "is required for a remove mutation: an entry is removed by identifier")
		}
	}
	return v.err()
}

// ConfigPatch is the payload of config.patch. ExpectedRevision is mandatory: a
// patch that does not name the revision it was built against is refused, so two
// windows editing the same setting can never silently overwrite each other.
type ConfigPatch struct {
	// ExpectedRevision is the config revision the patch was built against. The
	// daemon applies the patch only when the current revision is still this one
	// and answers a conflict otherwise.
	ExpectedRevision int64 `json:"expectedRevision"`
	// Origin identifies who sends the patch.
	Origin ConfigOrigin `json:"origin"`
	// Mutations are the changes, applied together or not at all.
	Mutations []ConfigMutation `json:"mutations"`
	// DryRun asks the daemon to validate the patch against the schema and the
	// revision without writing anything.
	DryRun bool `json:"dryRun,omitempty"`
	// Reason is the one line a person reads in the config history.
	Reason string `json:"reason,omitempty"`
}

// Validate returns a *ValidationError describing every invalid patch field.
func (p ConfigPatch) Validate() error {
	var v ValidationError
	requirePositive(&v, "expectedRevision", p.ExpectedRevision)
	v.absorb("origin", p.Origin.Validate())
	if len(p.Mutations) == 0 {
		v.add("mutations", "must contain at least one mutation")
	}
	type mutationTarget struct{ path, key string }
	seen := make(map[mutationTarget]struct{}, len(p.Mutations))
	for i, mutation := range p.Mutations {
		prefix := fmt.Sprintf("mutations[%d]", i)
		v.absorb(prefix, mutation.Validate())
		target := mutationTarget{path: mutation.Path, key: mutation.Key}
		if _, duplicate := seen[target]; duplicate {
			v.add(prefix, fmt.Sprintf("duplicate mutation of %q", mutation.Path))
			continue
		}
		seen[target] = struct{}{}
	}
	return v.err()
}

// ValidateAgainstSchema checks a patch against the config schema and the caller
// scope of its origin: every mutation must name a field the schema describes, a
// collection mutation must carry the identifier of the entry, a set value must
// satisfy the bounds of its field, and the caller scope must be allowed to write
// the field.
func (p ConfigPatch) ValidateAgainstSchema(schema ConfigSchema) error {
	if err := p.Validate(); err != nil {
		return err
	}
	var v ValidationError
	for i, mutation := range p.Mutations {
		prefix := fmt.Sprintf("mutations[%d]", i)
		field, known := schema.Field(mutation.Path)
		if !known {
			v.add(prefix+".path", fmt.Sprintf("%q is not a field of the config", mutation.Path))
			continue
		}
		if field.ReadOnly {
			v.add(prefix+".path", fmt.Sprintf("%q is read only", mutation.Path))
			continue
		}
		if !field.WritableBy(p.Origin.Kind) {
			v.add(prefix+".path", fmt.Sprintf("caller scope %q may not write %q", p.Origin.Kind, mutation.Path))
		}
		if field.Type == ConfigFieldCollection {
			if strings.TrimSpace(mutation.Key) == "" {
				v.add(prefix+".key", fmt.Sprintf("is required for the collection %q", mutation.Path))
				continue
			}
			if mutation.Op != ConfigMutationSet {
				continue
			}
			validateConfigValue(&v, configEntryField(field, mutation.Key), mutation.Value)
			continue
		}
		if mutation.Key != "" {
			v.add(prefix+".key", fmt.Sprintf("is only for a map-keyed collection (got %q)", mutation.Path))
		}
		if mutation.Op != ConfigMutationSet {
			v.add(prefix+".op", fmt.Sprintf("only a collection entry may be removed (got %q)", mutation.Path))
			continue
		}
		validateConfigValue(&v, field, mutation.Value)
	}
	return v.err()
}

// configEntryField builds the field a collection entry is validated against:
// the nested fields of a value struct, or the value type of a scalar.
func configEntryField(collection ConfigField, key string) ConfigField {
	if collection.ValueType == ConfigFieldObject {
		return ConfigField{
			Path:   collection.Path + "." + key,
			Name:   key,
			Type:   ConfigFieldObject,
			Fields: collection.Fields,
		}
	}
	return ConfigField{
		Path:   collection.Path + "." + key,
		Name:   key,
		Type:   collection.ValueType,
		Keyed:  collection.Keyed,
		Fields: collection.Fields,
	}
}

// ConfigPatchResult is the answer of config.patch: the revision the config now
// carries, or the revision it still carries when the patch was a dry run.
type ConfigPatchResult struct {
	// Revision is the revision of the config after the call. For a dry run it is
	// the revision the config would carry.
	Revision int64 `json:"revision"`
	// PreviousRevision is the revision the patch was applied against.
	PreviousRevision int64 `json:"previousRevision"`
	// Origin is the caller that applied the patch.
	Origin ConfigOrigin `json:"origin"`
	// Applied names every path the patch changed, in the order it changed them.
	Applied []string `json:"applied,omitempty"`
	// DryRun reports that nothing was written.
	DryRun bool `json:"dryRun,omitempty"`
	// ChangedAt is when the config changed.
	ChangedAt time.Time `json:"changedAt"`
}

// Validate returns a *ValidationError describing every invalid result field.
func (r ConfigPatchResult) Validate() error {
	var v ValidationError
	requirePositive(&v, "revision", r.Revision)
	requireNonNegative(&v, "previousRevision", r.PreviousRevision)
	v.absorb("origin", r.Origin.Validate())
	requireTime(&v, "changedAt", r.ChangedAt)
	return v.err()
}

// ConfigChangedEvent is the event the daemon publishes whenever the config
// changes, so every client rebuilds what it shows instead of polling. It always
// carries the origin of the change and the revision it produced.
type ConfigChangedEvent struct {
	// Revision is the revision the config carries after the change.
	Revision int64 `json:"revision"`
	// PreviousRevision is the revision before the change.
	PreviousRevision int64 `json:"previousRevision"`
	// Origin identifies who made the change.
	Origin ConfigOrigin `json:"origin"`
	// Paths names the config paths the change touched.
	Paths []string `json:"paths,omitempty"`
	// ChangedAt is when the change was applied.
	ChangedAt time.Time `json:"changedAt"`
}

// Validate returns a *ValidationError describing every invalid event field.
func (e ConfigChangedEvent) Validate() error {
	var v ValidationError
	requirePositive(&v, "revision", e.Revision)
	requireNonNegative(&v, "previousRevision", e.PreviousRevision)
	v.absorb("origin", e.Origin.Validate())
	requireEntries(&v, "paths", e.Paths, false)
	requireTime(&v, "changedAt", e.ChangedAt)
	return v.err()
}

// ConfigRollback is the payload of config.rollback: the config returns to the
// value of one earlier revision. It carries the revision the caller expected for
// the same reason a patch does.
type ConfigRollback struct {
	// ExpectedRevision is the current revision the caller expects.
	ExpectedRevision int64 `json:"expectedRevision"`
	// TargetRevision is the earlier revision whose values are restored.
	TargetRevision int64 `json:"targetRevision"`
	// Origin identifies who asked for the rollback.
	Origin ConfigOrigin `json:"origin"`
	// Reason is the one line a person reads in the config history.
	Reason string `json:"reason,omitempty"`
}

// Validate returns a *ValidationError describing every invalid rollback field.
func (r ConfigRollback) Validate() error {
	var v ValidationError
	requirePositive(&v, "expectedRevision", r.ExpectedRevision)
	requirePositive(&v, "targetRevision", r.TargetRevision)
	v.absorb("origin", r.Origin.Validate())
	if r.TargetRevision > r.ExpectedRevision {
		v.add("targetRevision", fmt.Sprintf("must not be newer than expectedRevision (%d > %d)", r.TargetRevision, r.ExpectedRevision))
	}
	return v.err()
}

// ConfigRollbackResult is the answer of config.rollback: the config keeps a new
// revision whose values are those of the target one, so history stays append
// only and a rollback is itself reversible.
type ConfigRollbackResult struct {
	// Revision is the new revision the config carries after the rollback.
	Revision int64 `json:"revision"`
	// TargetRevision is the revision whose values were restored.
	TargetRevision int64 `json:"targetRevision"`
	// Origin identifies who asked for the rollback.
	Origin ConfigOrigin `json:"origin"`
	// RestoredAt is when the rollback was applied.
	RestoredAt time.Time `json:"restoredAt"`
}

// Validate returns a *ValidationError describing every invalid result field.
func (r ConfigRollbackResult) Validate() error {
	var v ValidationError
	requirePositive(&v, "revision", r.Revision)
	requirePositive(&v, "targetRevision", r.TargetRevision)
	v.absorb("origin", r.Origin.Validate())
	requireTime(&v, "restoredAt", r.RestoredAt)
	return v.err()
}
