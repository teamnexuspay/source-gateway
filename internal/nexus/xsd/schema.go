// SPDX-License-Identifier: Apache-2.0

// Package xsd checks Nexus ISO 20022 messages against the 17 restrictive Nexus XSDs. The XSDs are
// compiled by tools/xsd2json.py into the JSON files in schemas/, which are embedded here, so the
// gateways and the chaincode run exactly the same checks with no external library and no cgo.
// Validation is deterministic, as chaincode requires.
package xsd

import (
	"embed"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"sort"
)

//go:embed schemas/*.json
var schemaFiles embed.FS

// Direction of a message relative to Nexus.
type Direction string

const (
	Inbound  Direction = "inbound"  // IPS operator → gateway
	Outbound Direction = "outbound" // gateway → IPS operator
)

// Message is one Nexus message profile, e.g. pacs.008.001.13 inbound.
type Message struct {
	Name      string // e.g. pacs.008.001.13
	Direction Direction
}

func (m Message) String() string    { return m.Name + " " + string(m.Direction) }
func (m Message) Namespace() string { return "urn:iso:std:iso:20022:tech:xsd:" + m.Name }
func (m Message) file() string {
	return "schemas/" + m.Name + "_Nexus_" + string(m.Direction) + ".json"
}

// The Nexus message profiles.
var (
	Pacs008In  = Message{"pacs.008.001.13", Inbound}
	Pacs008Out = Message{"pacs.008.001.13", Outbound}
	Pacs002In  = Message{"pacs.002.001.15", Inbound}
	Pacs002Out = Message{"pacs.002.001.15", Outbound}
	Acmt023In  = Message{"acmt.023.001.04", Inbound}
	Acmt023Out = Message{"acmt.023.001.04", Outbound}
	Acmt024In  = Message{"acmt.024.001.04", Inbound}
	Acmt024Out = Message{"acmt.024.001.04", Outbound}
	Pacs028In  = Message{"pacs.028.001.06", Inbound}
	Pacs028Out = Message{"pacs.028.001.06", Outbound}
	Camt054Out = Message{"camt.054.001.13", Outbound}
	Camt056Out = Message{"camt.056.001.11", Outbound}
	Camt029In  = Message{"camt.029.001.13", Inbound}
	Admi002In  = Message{"admi.002.001.01", Inbound}
	Admi002Out = Message{"admi.002.001.01", Outbound}
	Admi004In  = Message{"admi.004.001.02", Inbound}
	Admi004Out = Message{"admi.004.001.02", Outbound}
)

// All lists every profile.
var All = []Message{Acmt023In, Acmt023Out, Acmt024In, Acmt024Out, Admi002In, Admi002Out, Admi004In, Admi004Out,
	Camt029In, Camt054Out, Camt056Out, Pacs002In, Pacs002Out, Pacs008In, Pacs008Out, Pacs028In, Pacs028Out}

// ---- compiled schema model (mirrors tools/xsd2json.py) ----

type particle struct {
	E      string     `json:"e"`
	T      string     `json:"t"`
	Min    int        `json:"min"`
	Max    int        `json:"max"` // -1 = unbounded
	Choice []particle `json:"choice"`
}

type complexType struct {
	Seq   []particle `json:"seq"`
	Text  string     `json:"text"`
	Attrs []struct {
		Name     string `json:"name"`
		T        string `json:"t"`
		Required bool   `json:"required"`
	} `json:"attrs"`
}

type simpleType struct {
	Base           string     `json:"base"`
	Patterns       [][]string `json:"patterns"`
	Enum           []string   `json:"enum"`
	MinLength      string     `json:"minLength"`
	MaxLength      string     `json:"maxLength"`
	Length         string     `json:"length"`
	TotalDigits    string     `json:"totalDigits"`
	FractionDigits string     `json:"fractionDigits"`
	MinInclusive   string     `json:"minInclusive"`

	re   [][]*regexp.Regexp
	enum map[string]bool
	nums struct{ minLen, maxLen, length, total, fraction int }
	min  *big.Rat
}

type schema struct {
	NS   string `json:"ns"`
	Root struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"root"`
	Simple  map[string]*simpleType  `json:"simple"`
	Complex map[string]*complexType `json:"complex"`
}

var schemas = map[Message]*schema{}

func init() {
	for _, m := range All {
		b, err := schemaFiles.ReadFile(m.file())
		if err != nil {
			panic(fmt.Sprintf("xsd: missing schema %s", m.file()))
		}
		var s schema
		if err := json.Unmarshal(b, &s); err != nil {
			panic(fmt.Sprintf("xsd: %s: %v", m.file(), err))
		}
		if s.NS != m.Namespace() {
			panic(fmt.Sprintf("xsd: %s has namespace %s", m.file(), s.NS))
		}
		for name, st := range s.Simple {
			if err := st.compile(); err != nil {
				panic(fmt.Sprintf("xsd: %s type %s: %v", m.file(), name, err))
			}
		}
		schemas[m] = &s
	}
}

func atoi(s string) int {
	if s == "" {
		return -1
	}
	var n int
	fmt.Sscan(s, &n)
	return n
}

func (st *simpleType) compile() error {
	for _, step := range st.Patterns {
		var alts []*regexp.Regexp
		for _, p := range step {
			re, err := regexp.Compile(`^(?:` + p + `)$`)
			if err != nil {
				return fmt.Errorf("pattern %q: %v", p, err)
			}
			alts = append(alts, re)
		}
		st.re = append(st.re, alts)
	}
	if len(st.Enum) > 0 {
		st.enum = map[string]bool{}
		for _, v := range st.Enum {
			st.enum[v] = true
		}
	}
	st.nums.minLen, st.nums.maxLen, st.nums.length = atoi(st.MinLength), atoi(st.MaxLength), atoi(st.Length)
	st.nums.total, st.nums.fraction = atoi(st.TotalDigits), atoi(st.FractionDigits)
	if st.MinInclusive != "" {
		r, ok := new(big.Rat).SetString(st.MinInclusive)
		if !ok {
			return fmt.Errorf("minInclusive %q", st.MinInclusive)
		}
		st.min = r
	}
	return nil
}

// ElementOrder returns, for a complex type, the position of each child element name in its
// sequence (choice members share their choice's position). Used to put children in schema order.
func (s *schema) elementOrder(typeName string) map[string]int {
	ct := s.Complex[typeName]
	if ct == nil {
		return nil
	}
	order := map[string]int{}
	for i, p := range ct.Seq {
		if p.Choice != nil {
			for _, c := range p.Choice {
				order[c.E] = i
			}
		} else {
			order[p.E] = i
		}
	}
	return order
}

func (s *schema) childType(typeName, child string) string {
	ct := s.Complex[typeName]
	if ct == nil {
		return ""
	}
	for _, p := range ct.Seq {
		for _, c := range append([]particle{p}, p.Choice...) {
			if c.E == child {
				return c.T
			}
		}
	}
	return ""
}

// Canonicalize puts every element's children into the order the schema for m requires and drops
// nothing. Transformations add elements at the end; this makes the result valid again.
func Canonicalize(m Message, root *Node) {
	s := schemas[m]
	var visit func(n *Node, typ string)
	visit = func(n *Node, typ string) {
		order := s.elementOrder(typ)
		if order == nil {
			return
		}
		sort.SliceStable(n.Children, func(i, j int) bool {
			oi, ok1 := order[n.Children[i].Name]
			oj, ok2 := order[n.Children[j].Name]
			if !ok1 || !ok2 {
				return ok1 && !ok2
			}
			return oi < oj
		})
		for _, c := range n.Children {
			visit(c, s.childType(typ, c.Name))
		}
	}
	visit(root, s.Root.Type)
}

func joinPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

// Prune removes every element the schema for m does not allow at its position (for example
// fields an outbound profile marks Not Used), recursively. It returns the removed paths.
func Prune(m Message, root *Node) []string {
	s := schemas[m]
	var removed []string
	var visit func(n *Node, typ, path string)
	visit = func(n *Node, typ, path string) {
		order := s.elementOrder(typ)
		if order == nil {
			return
		}
		kept := n.Children[:0]
		for _, c := range n.Children {
			if _, ok := order[c.Name]; ok {
				kept = append(kept, c)
				visit(c, s.childType(typ, c.Name), joinPath(path, c.Name))
			} else {
				removed = append(removed, joinPath(path, c.Name))
			}
		}
		n.Children = kept
	}
	visit(root, s.Root.Type, root.Name)
	return removed
}
