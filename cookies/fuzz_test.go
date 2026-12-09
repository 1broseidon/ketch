package cookies

import (
	"net/url"
	"strings"
	"testing"
)

func FuzzParseCookies(f *testing.F) {
	f.Add("# Netscape HTTP Cookie File\n.example.com\tTRUE\t/\tTRUE\t2147483647\tsid\tabc123\n")
	f.Add("#HttpOnly_docs.example.com\tFALSE\t/guide\tFALSE\t0\tpref\tdark\n")
	f.Add("bad\tline\twith\tfew\tfields\n\x00\xff\n")
	f.Add("")

	httpsURL, _ := url.Parse("https://sub.example.com/guide/intro")
	httpURL, _ := url.Parse("http://sub.example.com/guide/intro")

	f.Fuzz(func(t *testing.T, data string) {
		if len(data) > 64*1024 {
			return
		}
		jar, err := Parse(strings.NewReader(data))
		if err != nil {
			return
		}
		if fp1, fp2 := jar.Fingerprint(), jar.Fingerprint(); fp1 != fp2 {
			t.Fatalf("Fingerprint not deterministic: %q != %q", fp1, fp2)
		}
		for _, c := range jar.For(httpURL) {
			if c.Secure {
				t.Fatalf("Secure cookie %q leaked to plain HTTP URL", c.Name)
			}
		}
		for _, c := range jar.For(httpsURL) {
			if !domainMatch(httpsURL.Hostname(), c) || !pathMatch(httpsURL.Path, c) {
				t.Fatalf("For returned non-matching cookie %+v", c)
			}
		}
	})
}
