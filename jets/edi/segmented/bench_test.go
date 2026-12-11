package segmented

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// bigNotice is one transaction of the fictional standard with n shipments of
// one package of ten items, each with a charge segment. With n 10,000 it is
// 6.3 MB and 250,008 segments; on 2026-12-04 it parsed at 13 to 15 MB/s on one
// core of a workstation, records counted and not written.
func bigNotice(n int) string {
	var b strings.Builder
	b.WriteString("IHD|010|SENDER0001|RECVR00001|000000007|^|:~\nGHD|SN|SENDER|RECEIVER|20261204|42|0100~\nTXH|WSN|0001~\n")
	segs := 1
	w := func(s string) { b.WriteString(s); b.WriteString("~\n"); segs++ }
	w("BEG|00|N-1|20261201")
	w(fmt.Sprintf("TOT|%d|%d.00", n*10, n*10*5))
	for i := 1; i <= n; i++ {
		w(fmt.Sprintf("SHP|S-%d|CARRIER|1", i))
		w("RFN|PO|PO-1")
		w("DTX|SH|20261201")
		w("PKG|P-1|BOX")
		w("MSR|WT:KG|10")
		for j := 1; j <= 10; j++ {
			w(fmt.Sprintf("ITM|%d|SKU-%d|1|5.00|widget", j, j))
			w("CHG|LN|FR|1.00|1|HD|0.50|1")
		}
	}
	segs++
	b.WriteString(fmt.Sprintf("TXT|%d|0001~\nGTR|1|42~\nITR|1|000000007~\n", segs))
	return b.String()
}

type countSink struct{ n int }

func (s *countSink) Write(string, []string) error { s.n++; return nil }
func (s *countSink) Commit() error                { return nil }
func (s *countSink) Discard() error               { return nil }

func BenchmarkParse(b *testing.B) {
	layout, err := os.ReadFile("testdata/widget_notice.edilayout.json")
	if err != nil {
		b.Fatal(err)
	}
	p, fs := NewParser(layout)
	if p == nil {
		b.Fatal(fs)
	}
	file := bigNotice(10000)
	b.SetBytes(int64(len(file)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rep, err := p.Parse(strings.NewReader(file), &countSink{})
		if err != nil || !rep.Accepted {
			b.Fatalf("%v %+v", err, rep.Faults)
		}
	}
}
