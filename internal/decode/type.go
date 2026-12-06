package decode

import (
	"bytes"
	"encoding/json"
	"math/big"
)

// Type is a decoded argument type. Of holds one *Type (list, set, negatable,
// optional) or []*Type (union, tuple, pattern).
type Type struct {
	Type       string
	Class      string   // for "unknown": the type's class (kind name, or the build's class word in hex)
	Values     []string // enum
	Table      *uint32  // reference: the referenced table (an id from 7.20 on, an address in older builds)
	Min, Max   *big.Int // int, int-range
	Of         any
	Name       string // pattern component name
	Prefix     string // printable delimiter before a pattern component
	SyntaxWord uint32 // unclassified, nonzero syntax bytes in a pattern component
	Literal    string // literal pattern token
}

func (t *Type) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"type":`)
	field := func(k string, v any) error {
		b.WriteString(`,"` + k + `":`)
		j, err := json.Marshal(v)
		b.Write(j)
		return err
	}
	j, _ := json.Marshal(t.Type)
	b.Write(j)
	var err error
	switch t.Type {
	case "unknown":
		if t.Class != "" {
			err = field("class", t.Class)
		}
	case "enum":
		v := t.Values
		if v == nil {
			v = []string{}
		}
		err = field("values", v)
	case "reference":
		err = field("table", t.Table)
	}
	if err == nil && t.Min != nil {
		if err = field("min", t.Min); err == nil {
			err = field("max", t.Max)
		}
	}
	if err == nil && t.Of != nil {
		err = field("of", t.Of)
	}
	if err == nil && t.Name != "" {
		err = field("name", t.Name)
	}
	if err == nil && t.Prefix != "" {
		err = field("prefix", t.Prefix)
	}
	if err == nil && t.SyntaxWord != 0 {
		err = field("syntaxWord", t.SyntaxWord)
	}
	if err == nil && t.Literal != "" {
		err = field("literal", t.Literal)
	}
	b.WriteByte('}')
	return b.Bytes(), err
}
