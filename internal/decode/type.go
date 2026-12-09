package decode

import (
	"bytes"
	"encoding/json"
	"math/big"
)

// Type describes a decoded argument.
type Type struct {
	Type       string
	Class      string   // for "unknown": the type's class (kind name, or the build's class word in hex)
	Values     []string // enum
	Table      *uint32  // reference: the referenced table (an id from 7.20 on, an address in older builds)
	Min, Max   *big.Int // int, int-range
	Element    *Type    // list, set, negatable, optional
	Members    []*Type  // union, tuple, pattern
	Name       string   // pattern component name
	Prefix     string   // printable delimiter before a pattern component
	SyntaxWord uint32   // unclassified, nonzero syntax bytes in a pattern component
	Literal    string   // literal pattern token
}

// MarshalJSON encodes a RouterOS argument type.
func (argumentType *Type) MarshalJSON() ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteString(`{"type":`)
	field := func(fieldName string, fieldValue any) error {
		buffer.WriteString(`,"`)
		buffer.WriteString(fieldName)
		buffer.WriteString(`":`)
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(fieldValue); err != nil {
			return err
		}
		buffer.Truncate(buffer.Len() - 1) // Encode appends a newline.
		return nil
	}
	encodedKind, _ := json.Marshal(argumentType.Type)
	buffer.Write(encodedKind)
	var err error
	switch argumentType.Type {
	case "unknown":
		if argumentType.Class != "" {
			err = field("class", argumentType.Class)
		}
	case "enum":
		enumValues := argumentType.Values
		if enumValues == nil {
			enumValues = []string{}
		}
		err = field("values", enumValues)
	case "reference":
		err = field("table", argumentType.Table)
	}
	if err == nil && argumentType.Min != nil {
		if err = field("min", argumentType.Min); err == nil {
			err = field("max", argumentType.Max)
		}
	}
	if err == nil {
		switch argumentType.Type {
		case "list", "set", "negatable", "optional":
			err = field("of", argumentType.Element)
		case "union", "tuple", "pattern":
			err = field("of", argumentType.Members)
		}
	}
	if err == nil && argumentType.Name != "" {
		err = field("name", argumentType.Name)
	}
	if err == nil && argumentType.Prefix != "" {
		err = field("prefix", argumentType.Prefix)
	}
	if err == nil && argumentType.SyntaxWord != 0 {
		err = field("syntaxWord", argumentType.SyntaxWord)
	}
	if err == nil && argumentType.Literal != "" {
		err = field("literal", argumentType.Literal)
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), err
}
