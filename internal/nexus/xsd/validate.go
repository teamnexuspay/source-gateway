// SPDX-License-Identifier: Apache-2.0

package xsd

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// Issue is one schema violation.
type Issue struct {
	Path string // e.g. Document/FIToFICstmrCdtTrf/GrpHdr/MsgId
	Line int
	Msg  string
}

func (i Issue) String() string { return fmt.Sprintf("line %d: %s: %s", i.Line, i.Path, i.Msg) }

// Error collects the issues of an invalid message.
type Error struct {
	Message Message
	Issues  []Issue
}

func (e *Error) Error() string {
	var parts []string
	for i, is := range e.Issues {
		if i == 5 {
			parts = append(parts, fmt.Sprintf("and %d more", len(e.Issues)-5))
			break
		}
		parts = append(parts, is.String())
	}
	return fmt.Sprintf("%s fails its Nexus XSD: %s", e.Message, strings.Join(parts, "; "))
}

// ErrUnknownMessage is returned when the namespace has no Nexus profile in that direction.
var ErrUnknownMessage = errors.New("no Nexus XSD for this message")

// Detect returns the profile for a document's namespace in a direction.
func Detect(ns string, dir Direction) (Message, error) {
	for _, m := range All {
		if m.Direction == dir && m.Namespace() == ns {
			return m, nil
		}
	}
	return Message{}, fmt.Errorf("%w: %s %s", ErrUnknownMessage, ns, dir)
}

// Validate parses and checks a document against the profile m. It returns the parsed tree, so
// callers read fields from the same data that was validated.
func Validate(m Message, data []byte) (*Node, error) {
	root, ns, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if ns != m.Namespace() {
		return nil, &Error{m, []Issue{{Path: root.Name, Line: root.Line, Msg: "namespace " + ns + ", expected " + m.Namespace()}}}
	}
	if issues := ValidateTree(m, root); len(issues) > 0 {
		return nil, &Error{m, issues}
	}
	return root, nil
}

// ValidateTree checks an already parsed tree.
func ValidateTree(m Message, root *Node) []Issue {
	s := schemas[m]
	v := &validator{s: s}
	if root.Name != s.Root.Name {
		return []Issue{{Path: root.Name, Line: root.Line, Msg: "root element must be " + s.Root.Name}}
	}
	v.element(root, s.Root.Type, root.Name)
	return v.issues
}

type validator struct {
	s      *schema
	issues []Issue
}

func (v *validator) add(n *Node, path, format string, a ...any) {
	line := 0
	if n != nil {
		line = n.Line
	}
	v.issues = append(v.issues, Issue{Path: path, Line: line, Msg: fmt.Sprintf(format, a...)})
}

func (v *validator) element(n *Node, typ, path string) {
	if ct, ok := v.s.Complex[typ]; ok {
		if ct.Text != "" {
			v.simpleContent(n, ct, path)
			return
		}
		if len(n.Attrs) > 0 {
			v.add(n, path, "attribute %s not allowed", n.Attrs[0].Name)
		}
		if len(n.Children) == 0 && strings.TrimSpace(n.Text) != "" {
			v.add(n, path, "text not allowed in %s", n.Name)
		}
		v.sequence(n, ct.Seq, path)
		return
	}
	st, ok := v.s.Simple[typ]
	if !ok {
		v.add(n, path, "unknown type %s", typ)
		return
	}
	if len(n.Children) > 0 {
		v.add(n, path, "child elements not allowed")
		return
	}
	if len(n.Attrs) > 0 {
		v.add(n, path, "attribute %s not allowed", n.Attrs[0].Name)
	}
	if msg := st.check(n.Text); msg != "" {
		v.add(n, path, "%s", msg)
	}
}

func (v *validator) simpleContent(n *Node, ct *complexType, path string) {
	if len(n.Children) > 0 {
		v.add(n, path, "child elements not allowed")
		return
	}
	if msg := v.s.Simple[ct.Text].check(n.Text); msg != "" {
		v.add(n, path, "%s", msg)
	}
	seen := map[string]bool{}
	for _, a := range ct.Attrs {
		seen[a.Name] = true
		val := n.Attr(a.Name)
		has := false
		for _, x := range n.Attrs {
			has = has || x.Name == a.Name
		}
		if !has {
			if a.Required {
				v.add(n, path, "attribute %s is required", a.Name)
			}
			continue
		}
		if msg := v.s.Simple[a.T].check(val); msg != "" {
			v.add(n, path+"/@"+a.Name, "%s", msg)
		}
	}
	for _, x := range n.Attrs {
		if !seen[x.Name] {
			v.add(n, path, "attribute %s not allowed", x.Name)
		}
	}
}

// sequence matches children against the particles greedily; the Nexus schemas satisfy XSD's
// unique particle attribution rule, so greedy matching is exact.
func (v *validator) sequence(n *Node, seq []particle, path string) {
	kids := n.Children
	i := 0
	take := func(p particle) {
		count := 0
		for i < len(kids) && kids[i].Name == p.E && (p.Max < 0 || count < p.Max) {
			v.element(kids[i], p.T, joinPath(path, kids[i].Name))
			i++
			count++
		}
		if count < p.Min {
			v.add(n, joinPath(path, p.E), "missing (at least %d required)", p.Min)
		}
	}
	for _, p := range seq {
		if p.Choice == nil {
			take(p)
			continue
		}
		var hit *particle
		if i < len(kids) {
			for k := range p.Choice {
				if p.Choice[k].E == kids[i].Name {
					hit = &p.Choice[k]
				}
			}
		}
		if hit == nil {
			if p.Min > 0 {
				names := make([]string, len(p.Choice))
				for k, c := range p.Choice {
					names[k] = c.E
				}
				v.add(n, path, "one of %s is required", strings.Join(names, ", "))
			}
			continue
		}
		take(*hit)
	}
	for ; i < len(kids); i++ {
		v.add(kids[i], joinPath(path, kids[i].Name), "element not allowed here")
	}
}

var (
	reDecimal  = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)$`)
	reDate     = regexp.MustCompile(`^(-?\d{4,})-(\d{2})-(\d{2})(Z|[+-]\d{2}:\d{2})?$`)
	reDateTime = regexp.MustCompile(`^(-?\d{4,})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(\.\d+)?(Z|[+-]\d{2}:\d{2})?$`)
	reGYear    = regexp.MustCompile(`^-?\d{4,}(Z|[+-]\d{2}:\d{2})?$`)
)

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func validDate(y, m, d string) bool {
	_, err := time.Parse("2006-01-02", fmt.Sprintf("%04s-%s-%s", strings.TrimPrefix(y, "-"), m, d))
	return err == nil
}

// check returns "" if text is a valid value, or why not.
func (st *simpleType) check(text string) string {
	v := text
	if st.Base != "string" {
		v = collapse(text)
	}
	switch st.Base {
	case "decimal":
		if !reDecimal.MatchString(v) {
			return fmt.Sprintf("%q is not a decimal", v)
		}
	case "date":
		m := reDate.FindStringSubmatch(v)
		if m == nil || !validDate(m[1], m[2], m[3]) {
			return fmt.Sprintf("%q is not a date", v)
		}
	case "dateTime":
		m := reDateTime.FindStringSubmatch(v)
		if m == nil || !validDate(m[1], m[2], m[3]) || m[4] > "24" || m[5] > "59" || m[6] > "59" {
			return fmt.Sprintf("%q is not a dateTime", v)
		}
	case "boolean":
		if v != "true" && v != "false" && v != "1" && v != "0" {
			return fmt.Sprintf("%q is not a boolean", v)
		}
	case "gYear":
		if !reGYear.MatchString(v) {
			return fmt.Sprintf("%q is not a year", v)
		}
	}
	if st.enum != nil && !st.enum[v] {
		return fmt.Sprintf("%q is not an allowed value", v)
	}
	n := st.nums
	if st.Base == "string" {
		l := utf8.RuneCountInString(v)
		if n.length >= 0 && l != n.length {
			return fmt.Sprintf("length %d, must be %d", l, n.length)
		}
		if n.minLen >= 0 && l < n.minLen {
			return fmt.Sprintf("length %d, minimum %d", l, n.minLen)
		}
		if n.maxLen >= 0 && l > n.maxLen {
			return fmt.Sprintf("length %d, maximum %d", l, n.maxLen)
		}
	}
	if st.Base == "decimal" {
		intPart, frac, _ := strings.Cut(strings.TrimLeft(v, "+-"), ".")
		intPart = strings.TrimLeft(intPart, "0")
		frac = strings.TrimRight(frac, "0")
		if n.fraction >= 0 && len(frac) > n.fraction {
			return fmt.Sprintf("%q has more than %d decimals", v, n.fraction)
		}
		if n.total >= 0 && len(intPart)+len(frac) > n.total {
			return fmt.Sprintf("%q has more than %d digits", v, n.total)
		}
		if st.min != nil {
			r, _ := new(big.Rat).SetString(v)
			if r.Cmp(st.min) < 0 {
				return fmt.Sprintf("%q is below the minimum %s", v, st.MinInclusive)
			}
		}
	}
	for _, alts := range st.re {
		ok := false
		for _, re := range alts {
			if re.MatchString(v) {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Sprintf("%q does not match the required format", v)
		}
	}
	return ""
}
