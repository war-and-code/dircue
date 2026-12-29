package manifestfacts

import (
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestXMLDecodedBeforeFacts(t *testing.T) {
	latin := []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><project><!-- caf\xe9 --><dependencies><dependency><groupId>g</groupId><artifactId>a</artifactId><version>1</version></dependency></dependencies></project>")
	c := New()
	c.Observe("pom.xml", "complete", latin)
	f := c.Result().Files[0]
	if f.SHA256 != digest(latin) || f.RemainderSHA256 == "" || len(f.Order) != 1 || f.ExclusionsSHA256 == "" {
		t.Fatalf("latin-1 POM: %+v", f)
	}
	xml := `<?xml version="1.0" encoding="UTF-16"?><Project><ItemGroup><PackageReference Include="A" Version="1" /></ItemGroup></Project>`
	raw := []byte{0xff, 0xfe}
	for _, v := range utf16.Encode([]rune(xml)) {
		raw = binary.LittleEndian.AppendUint16(raw, v)
	}
	c = New()
	c.Observe("a.csproj", "complete", raw)
	f = c.Result().Files[0]
	if f.SHA256 != digest(raw) || f.RemainderSHA256 == "" || f.ImportsSHA256 == "" {
		t.Fatalf("UTF-16 project: %+v", f)
	}
}
func TestOrderTokenBoundsAndNormalizedRequirements(t *testing.T) {
	_, _, a := requirements([]byte("Example_Pkg==1\nb==1\n"))
	_, _, b := requirements([]byte("example-pkg==2\nb==1\n"))
	if len(a) != 2 || a[0] != b[0] {
		t.Fatal("normalized identity mismatch")
	}
	var lines []string
	for i := 0; i < 129; i++ {
		lines = append(lines, fmt.Sprintf("pkg%d==1", i))
	}
	_, hash, tokens := requirements([]byte(strings.Join(lines, "\n")))
	if hash == "" || len(tokens) != 0 {
		t.Fatal("cap did not discard order tokens")
	}
}
