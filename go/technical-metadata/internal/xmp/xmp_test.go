package xmp

import (
	"reflect"
	"testing"
)

const elementForm = `<rdf:Description>
 <xmpMM:DerivedFrom rdf:parseType="Resource">
  <stRef:instanceID>xmp.iid:1</stRef:instanceID>
  <stRef:documentID>xmp.did:parent</stRef:documentID>
 </xmpMM:DerivedFrom>
 <xmpMM:History><rdf:Seq>
  <rdf:li rdf:parseType="Resource"><stEvt:action>created</stEvt:action><stEvt:when>2025-11-07T12:36:39</stEvt:when><stEvt:softwareAgent>Adobe Photoshop 25.12 (Macintosh)</stEvt:softwareAgent></rdf:li>
  <rdf:li rdf:parseType="Resource"><stEvt:action>saved</stEvt:action><stEvt:when>2026-03-28T06:59:30-04:00</stEvt:when><stEvt:changed>/</stEvt:changed></rdf:li>
 </rdf:Seq></xmpMM:History>
</rdf:Description>`

const attributeForm = `<rdf:Description xmpMM:DocumentID="xmp.did:me">
 <xmpMM:DerivedFromX stRef:documentID="wrong"/>
 <xmpMM:DerivedFrom stRef:instanceID="xmp.iid:1" stRef:documentID="xmp.did:parent"/>
 <xmpMM:History><rdf:Seq>
  <rdf:li stEvt:action="created" stEvt:when="2025-11-07T12:36:39" stEvt:softwareAgent="Photoshop &amp; co"/>
  <rdf:li stEvt:action="converted" stEvt:parameters="from image/jpeg"/>
 </rdf:Seq></xmpMM:History>
</rdf:Description>`

func TestDerivedFromBothForms(t *testing.T) {
	for name, p := range map[string]string{"element": elementForm, "attribute": attributeForm} {
		if got := Get(Struct([]byte(p), "xmpMM:DerivedFrom"), "stRef:documentID"); got != "xmp.did:parent" {
			t.Errorf("%s form: DerivedFrom documentID = %q", name, got)
		}
	}
}

func TestStructAbsent(t *testing.T) {
	if s := Struct([]byte(elementForm), "xmpMM:Ingredients"); s != nil {
		t.Errorf("Struct = %q, want nil", s)
	}
}

func TestHistoryElementForm(t *testing.T) {
	want := []Event{
		{Action: "created", When: "2025-11-07T12:36:39", SoftwareAgent: "Adobe Photoshop 25.12 (Macintosh)"},
		{Action: "saved", When: "2026-03-28T06:59:30-04:00", Changed: "/"},
	}
	if got := History([]byte(elementForm)); !reflect.DeepEqual(got, want) {
		t.Errorf("History = %+v", got)
	}
}

func TestHistoryAttributeForm(t *testing.T) {
	want := []Event{
		{Action: "created", When: "2025-11-07T12:36:39", SoftwareAgent: "Photoshop & co"},
		{Action: "converted"},
	}
	if got := History([]byte(attributeForm)); !reflect.DeepEqual(got, want) {
		t.Errorf("History = %+v", got)
	}
}

func TestHistoryAbsent(t *testing.T) {
	if got := History([]byte(`<rdf:Description/>`)); got != nil {
		t.Errorf("History = %+v", got)
	}
}
