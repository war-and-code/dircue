package shapes

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func inspect(name, s string) Observation {
	return Inspect(context.Background(), name, int64(len(s)), []byte(s))
}
func TestJSONLRecordsAndValuesOmitted(t *testing.T) {
	data := "{\"user\":\"secret-value\",\"tags\":[1,2]}\n{\"user\":null,\"tags\":[]}\n"
	o := inspect("data.jsonl", data)
	if o.Status != "complete" || o.Records != 2 || len(o.Groups) != 2 {
		t.Fatalf("%+v", o)
	}
	b, _ := json.Marshal(o)
	if strings.Contains(string(b), "secret-value") {
		t.Fatal("value leaked")
	}
	if !reflect.DeepEqual(o, inspect("data.jsonl", data)) {
		t.Fatal("nondeterministic")
	}
}
func TestPrefixPartialAndMalformed(t *testing.T) {
	o := Inspect(context.Background(), "x.jsonl", 100, []byte("{\"a\":1}\n{\"a\":"))
	if o.Records != 1 || o.StopReason != "partial_record" || o.ConsumedBytes != 8 {
		t.Fatalf("%+v", o)
	}
	o = inspect("x.jsonl", "{\"a\":1}\nnot json\n")
	if o.Records != 1 || o.StopReason != "invalid_syntax" {
		t.Fatalf("%+v", o)
	}
	o = inspect("x.jsonl", "")
	if o.Status != "complete" || o.Records != 0 {
		t.Fatalf("%+v", o)
	}
}
func TestXMLNamespacesAndTruncation(t *testing.T) {
	data := `<root xmlns:a="urn:a" xmlns:b="urn:b"><a:item x="secret">one</a:item><b:item>two</b:item></root>`
	o := inspect("x.xml", data)
	if o.Status != "complete" || o.Records != 2 || len(o.Groups) != 2 {
		t.Fatalf("%+v", o)
	}
	b, _ := json.Marshal(o)
	if strings.Contains(string(b), "secret") || strings.Contains(string(b), "one") {
		t.Fatalf("value leaked: %s", b)
	}
	o = Inspect(context.Background(), "x.xml", 100, []byte("<root><item>one</item><item>"))
	if o.Records != 1 || o.Status != "partial" {
		t.Fatalf("%+v", o)
	}
	o = inspect("x.xml", `<!DOCTYPE x [<!ENTITY ext SYSTEM "file:///etc/passwd">]><x>&ext;</x>`)
	if o.StopReason != "unsupported_syntax" || o.Records != 0 {
		t.Fatalf("%+v", o)
	}
}
func TestNameSuppression(t *testing.T) {
	s := `{"sensitive-key":{"other":"value"}}` + "\n"
	o := InspectWithOptions(context.Background(), "x.jsonl", int64(len(s)), []byte(s), Options{SuppressNames: true})
	b, _ := json.Marshal(o)
	if strings.Contains(string(b), "sensitive-key") || strings.Contains(string(b), "other") || o.Names != "suppressed" {
		t.Fatal(string(b))
	}
	x := `<private xmlns="urn:private"><record attr="v"/></private>`
	o = InspectWithOptions(context.Background(), "x.xml", int64(len(x)), []byte(x), Options{SuppressNames: true})
	b, _ = json.Marshal(o)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), "urn:private") || strings.Contains(string(b), "/a:4:attr") {
		t.Fatal(string(b))
	}
}
func TestBoundsAndCancellation(t *testing.T) {
	deep := strings.Repeat("[", MaxDepth+1) + "0" + strings.Repeat("]", MaxDepth+1) + "\n"
	if o := inspect("x.jsonl", deep); o.StopReason != "depth_limit" || o.Records != 0 {
		t.Fatalf("%+v", o)
	}
	var b strings.Builder
	b.WriteByte('{')
	for i := 0; i < MaxPaths+10; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "\"k%d\":0", i)
	}
	b.WriteString("}\n")
	if o := inspect("x.jsonl", b.String()); o.StopReason != "path_limit" || o.Records != 0 {
		t.Fatalf("%+v", o)
	}
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if o := Inspect(c, "x.xml", 4, []byte("<x/>")); o.StopReason != "cancelled" {
		t.Fatalf("%+v", o)
	}
	if o := inspect("x.txt", "hello"); o.Status != "unsupported" {
		t.Fatalf("%+v", o)
	}
}
func TestCompatibleContexts(t *testing.T) {
	a := inspect("a.jsonl", "{}\n")
	b := inspect("b.jsonl", "[]\n")
	if !Compatible(a, b) {
		t.Fatal("expected compatible")
	}
	b.Names = "suppressed"
	if Compatible(a, b) {
		t.Fatal("names differ")
	}
	b = a
	b.Status = "partial"
	if Compatible(a, b) {
		t.Fatal("partial")
	}
}
func BenchmarkInspectJSONL(b *testing.B) {
	data := []byte(strings.Repeat("{\"a\":1,\"b\":[true,false]}\n", 4000))
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		Inspect(context.Background(), "x.jsonl", int64(len(data)), data)
	}
}
func BenchmarkInspectXML(b *testing.B) {
	data := []byte("<root>" + strings.Repeat("<item a=\"x\"><value>1</value></item>", 4000) + "</root>")
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		Inspect(context.Background(), "x.xml", int64(len(data)), data)
	}
}

func TestLargeFileUsesOnlyProvidedPrefix(t *testing.T) {
	prefix := []byte("{\"a\":1}\n{\"partial\":")
	a := Inspect(context.Background(), "large.jsonl", 8<<30, prefix)
	b := Inspect(context.Background(), "large.jsonl", 16<<30, prefix)
	if a.Records != 1 || a.StopReason != "partial_record" || a.AdmittedBytes != len(prefix) || b.Records != a.Records || !reflect.DeepEqual(a.Paths, b.Paths) {
		t.Fatalf("%+v / %+v", a, b)
	}
}

func TestRejectInconsistentExtentBeforeTruncation(t *testing.T) {
	data := make([]byte, MaxBytes+1)
	o := Inspect(context.Background(), "x.jsonl", MaxBytes, data)
	if o.Status != "uninspected" || o.StopReason != "inconsistent_size" {
		t.Fatalf("%+v", o)
	}
}

func TestUnicodeAndDuplicateAttributes(t *testing.T) {
	for _, data := range []string{`{"\ud800":1}`, "\u00a0{}"} {
		if o := inspect("test.jsonl", data); o.Status != "partial" || o.Records != 0 {
			t.Fatal(o)
		}
	}
	xml := "\ufeff<root><ok/><bad a='1' a='2'/></root>"
	if o := inspect("test.xml", xml); o.StopReason != "invalid_syntax" || o.Records != 1 || o.ConsumedBytes != len("\ufeff<root><ok/>") {
		t.Fatal(o)
	}
}
