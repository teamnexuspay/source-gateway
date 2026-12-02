// SPDX-License-Identifier: Apache-2.0

package xsd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sample(t *testing.T, m Message) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "contracts", "samples", m.Name+"_"+string(m.Direction)+".xml"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEverySampleIsValid(t *testing.T) {
	for _, m := range All {
		if _, err := Validate(m, sample(t, m)); err != nil {
			t.Errorf("%s: %v", m, err)
		}
	}
}

// testdata/corpus holds mutated samples with libxml2's verdict (lxml). The Go validator must
// agree on every one; a disagreement means the two read the XSDs differently. During
// development the same comparison ran on about 19,000 mutations with no disagreement.
func TestAgreesWithLxml(t *testing.T) {
	b, err := os.ReadFile("testdata/corpus/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		File, Msg, Dir, Op string
		Valid              bool
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		data, err := os.ReadFile(filepath.Join("testdata", "corpus", c.File))
		if err != nil {
			t.Fatal(err)
		}
		_, err = Validate(Message{c.Msg, Direction(c.Dir)}, data)
		if (err == nil) != c.Valid {
			t.Errorf("%s: lxml says valid=%v, got %v", c.File, c.Valid, err)
		}
	}
}

func TestRefusesDangerousXML(t *testing.T) {
	for name, doc := range map[string]string{
		"doctype":    `<?xml version="1.0"?><!DOCTYPE d [<!ENTITY x SYSTEM "file:///etc/passwd">]><Document xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.008.001.13">&x;</Document>`,
		"two roots":  `<Document xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.008.001.13"/><Document/>`,
		"foreign ns": `<Document xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.008.001.13"><x:A xmlns:x="urn:other"/></Document>`,
		"pi":         `<?xml-stylesheet href="x"?><Document xmlns="urn:iso:std:iso:20022:tech:xsd:pacs.008.001.13"/>`,
	} {
		if _, err := Validate(Pacs008In, []byte(doc)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWrongNamespaceOrProfile(t *testing.T) {
	if _, err := Validate(Pacs002In, sample(t, Pacs008In)); err == nil {
		t.Fatal("pacs.008 accepted as pacs.002")
	}
	if _, err := Detect("urn:iso:std:iso:20022:tech:xsd:pacs.009.001.10", Inbound); !errors.Is(err, ErrUnknownMessage) {
		t.Fatal(err)
	}
	if m, err := Detect(Pacs008In.Namespace(), Outbound); err != nil || m != Pacs008Out {
		t.Fatal(m, err)
	}
}

func TestIssuesCarryPathAndLine(t *testing.T) {
	bad := strings.Replace(string(sample(t, Pacs008In)), "<ChrgBr>DEBT</ChrgBr>", "<ChrgBr>XXXX</ChrgBr>", 1)
	_, err := Validate(Pacs008In, []byte(bad))
	var xe *Error
	if !errors.As(err, &xe) || !strings.HasSuffix(xe.Issues[0].Path, "CdtTrfTxInf/ChrgBr") || xe.Issues[0].Line == 0 {
		t.Fatalf("%v", err)
	}
}

func TestMarshalRoundTripAndCanonicalize(t *testing.T) {
	root, ns, err := Parse(sample(t, Pacs008Out))
	if err != nil {
		t.Fatal(err)
	}
	tx := root.Find("FIToFICstmrCdtTrf/CdtTrfTxInf")
	agt := tx.Child("InstgAgt")
	tx.Remove("InstgAgt")
	tx.Children = append(tx.Children, agt)
	if _, err := Validate(Pacs008Out, Marshal(root, ns)); err == nil {
		t.Fatal("out-of-order document accepted")
	}
	Canonicalize(Pacs008Out, root)
	if _, err := Validate(Pacs008Out, Marshal(root, ns)); err != nil {
		t.Fatal(err)
	}
}
