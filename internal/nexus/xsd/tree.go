// SPDX-License-Identifier: Apache-2.0

package xsd

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Node is one XML element. Children keep document order, which the Nexus schemas depend on.
type Node struct {
	Name     string // local name; every element must be in the document's namespace
	Attrs    []Attr
	Text     string // character data of a leaf element
	Children []*Node
	Line     int
}

// Attr is an unqualified attribute such as Ccy="EUR".
type Attr struct{ Name, Value string }

// Child returns the first child with the given name, or nil.
func (n *Node) Child(name string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// All returns every child with the given name.
func (n *Node) All(name string) []*Node {
	if n == nil {
		return nil
	}
	var out []*Node
	for _, c := range n.Children {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

// Find follows a slash-separated path of child names, e.g. "GrpHdr/MsgId"; nil if any step is missing.
func (n *Node) Find(path string) *Node {
	cur := n
	for _, p := range strings.Split(path, "/") {
		cur = cur.Child(p)
		if cur == nil {
			return nil
		}
	}
	return cur
}

// Value is the trimmed text at path, or "".
func (n *Node) Value(path string) string {
	if c := n.Find(path); c != nil {
		return strings.TrimSpace(c.Text)
	}
	return ""
}

// Attr returns an attribute value, or "".
func (n *Node) Attr(name string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.Attrs {
		if a.Name == name {
			return a.Value
		}
	}
	return ""
}

// SetAttr sets or adds an attribute.
func (n *Node) SetAttr(name, value string) {
	for i, a := range n.Attrs {
		if a.Name == name {
			n.Attrs[i].Value = value
			return
		}
	}
	n.Attrs = append(n.Attrs, Attr{name, value})
}

// Remove deletes every child with the given name.
func (n *Node) Remove(name string) {
	kept := n.Children[:0]
	for _, c := range n.Children {
		if c.Name != name {
			kept = append(kept, c)
		}
	}
	n.Children = kept
}

// Ensure returns the child at path, creating missing elements (appended; Canonicalize fixes order).
func (n *Node) Ensure(path string) *Node {
	cur := n
	for _, p := range strings.Split(path, "/") {
		next := cur.Child(p)
		if next == nil {
			next = &Node{Name: p}
			cur.Children = append(cur.Children, next)
		}
		cur = next
	}
	return cur
}

// Set writes text at path, creating elements as needed.
func (n *Node) Set(path, text string) *Node {
	c := n.Ensure(path)
	c.Text = text
	c.Children = nil
	return c
}

// Clone copies the subtree.
func (n *Node) Clone() *Node {
	if n == nil {
		return nil
	}
	c := &Node{Name: n.Name, Text: n.Text, Line: n.Line, Attrs: append([]Attr(nil), n.Attrs...)}
	for _, k := range n.Children {
		c.Children = append(c.Children, k.Clone())
	}
	return c
}

// ErrMalformed is returned for input that is not well-formed or not allowed (DTDs, mixed content).
var ErrMalformed = errors.New("malformed XML")

const maxDepth = 64

// Parse reads a document into a tree and returns its root and namespace. DOCTYPE declarations,
// processing instructions other than the XML declaration, elements outside the root namespace
// and mixed content are refused, so no entity expansion or external reference can happen.
func Parse(data []byte) (*Node, string, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true
	var stack []*Node
	var root *Node
	var ns string
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", fmt.Errorf("%w: %v", ErrMalformed, err)
		}
		line, _ := d.InputPos()
		switch t := tok.(type) {
		case xml.StartElement:
			if root != nil && len(stack) == 0 {
				return nil, "", fmt.Errorf("%w: more than one root element", ErrMalformed)
			}
			if len(stack) >= maxDepth {
				return nil, "", fmt.Errorf("%w: nested too deeply", ErrMalformed)
			}
			if root == nil {
				ns = t.Name.Space
			} else if t.Name.Space != ns {
				return nil, "", fmt.Errorf("%w: line %d: element %s is not in namespace %s", ErrMalformed, line, t.Name.Local, ns)
			}
			n := &Node{Name: t.Name.Local, Line: line}
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" || (a.Name.Space == "" && a.Name.Local == "xmlns") {
					continue
				}
				if a.Name.Space != "" {
					return nil, "", fmt.Errorf("%w: line %d: qualified attribute %s:%s", ErrMalformed, line, a.Name.Space, a.Name.Local)
				}
				n.Attrs = append(n.Attrs, Attr{a.Name.Local, a.Value})
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				if strings.TrimSpace(p.Text) != "" {
					return nil, "", fmt.Errorf("%w: line %d: mixed content in %s", ErrMalformed, line, p.Name)
				}
				p.Text = ""
				p.Children = append(p.Children, n)
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 0 {
				if strings.TrimSpace(string(t)) != "" {
					return nil, "", fmt.Errorf("%w: text outside the root element", ErrMalformed)
				}
				continue
			}
			p := stack[len(stack)-1]
			if len(p.Children) > 0 {
				if strings.TrimSpace(string(t)) != "" {
					return nil, "", fmt.Errorf("%w: line %d: mixed content in %s", ErrMalformed, line, p.Name)
				}
				continue
			}
			p.Text += string(t)
		case xml.Directive:
			return nil, "", fmt.Errorf("%w: DOCTYPE and other directives are not allowed", ErrMalformed)
		case xml.ProcInst:
			if t.Target != "xml" {
				return nil, "", fmt.Errorf("%w: processing instruction %s", ErrMalformed, t.Target)
			}
		}
	}
	if root == nil {
		return nil, "", fmt.Errorf("%w: no root element", ErrMalformed)
	}
	for _, n := range walk(root) {
		if len(n.Children) > 0 {
			n.Text = ""
		}
	}
	return root, ns, nil
}

func walk(n *Node) []*Node {
	out := []*Node{n}
	for _, c := range n.Children {
		out = append(out, walk(c)...)
	}
	return out
}

// Marshal writes the tree as an indented UTF-8 document in namespace ns.
func Marshal(root *Node, ns string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	write(&b, root, ns, 0)
	return b.Bytes()
}

func write(b *bytes.Buffer, n *Node, ns string, depth int) {
	indent := strings.Repeat("  ", depth)
	b.WriteString(indent + "<" + n.Name)
	if depth == 0 {
		b.WriteString(` xmlns="`)
		xml.EscapeText(b, []byte(ns))
		b.WriteString(`"`)
	}
	for _, a := range n.Attrs {
		b.WriteString(" " + a.Name + `="`)
		xml.EscapeText(b, []byte(a.Value))
		b.WriteString(`"`)
	}
	if len(n.Children) == 0 {
		b.WriteString(">")
		xml.EscapeText(b, []byte(n.Text))
		b.WriteString("</" + n.Name + ">\n")
		return
	}
	b.WriteString(">\n")
	for _, c := range n.Children {
		write(b, c, ns, depth+1)
	}
	b.WriteString(indent + "</" + n.Name + ">\n")
}
