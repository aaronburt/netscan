package report

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aaronburt/netscan/internal/store"
)

type coveredFixture struct {
	*fixture
	cov store.Coverage
	err error
}

func (c *coveredFixture) QueryCoverage(fromMS, toMS int64) (store.Coverage, error) {
	if c.err != nil {
		return store.Coverage{}, c.err
	}
	cov := c.cov
	if cov.FromMS < fromMS {
		cov.FromMS = fromMS
	}
	cov.ToMS = toMS
	return cov, nil
}

func renderPage(t *testing.T, src Source, p Period) (string, *Report) {
	t.Helper()
	r, err := Build(src, fixtureOptions(p))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Render(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String(), r
}

func TestCoverageShownWhenRecorded(t *testing.T) {
	week := int64(7 * 24 * time.Hour / time.Millisecond)
	src := &coveredFixture{fixture: newFixture(8), cov: store.Coverage{Have: true, FirstMS: 1, CoveredMS: week - 2*3_600_000}}
	page, r := renderPage(t, src, Period7d)
	checkPage(t, "covered", page, r)
	if r.CoverageLate() {
		t.Fatal("coverage from before the period should not read as late")
	}
	if !strings.Contains(page, r.CoverageText()+"%") || strings.Contains(page, "Not recorded") {
		t.Fatalf("want coverage figure %s%% and no Not recorded", r.CoverageText())
	}
	if !strings.Contains(page, "2 h") {
		t.Error("want the unmonitored time named")
	}
}

func TestCoverageLateStart(t *testing.T) {
	start := fixtureNow.Add(-24 * time.Hour).UnixMilli()
	src := &coveredFixture{fixture: newFixture(8), cov: store.Coverage{Have: true, FirstMS: start, FromMS: start, CoveredMS: 24 * 3_600_000}}
	page, r := renderPage(t, src, Period7d)
	if !r.CoverageLate() || r.CoverageText() != "100.0" {
		t.Fatalf("want late 100%%, got late=%v %s", r.CoverageLate(), r.CoverageText())
	}
	if !strings.Contains(page, "monitored since") {
		t.Error("want the start of coverage recording named")
	}
}

func TestCoverageErrorIsReturned(t *testing.T) {
	src := &coveredFixture{fixture: newFixture(2), err: errors.New("coverage broke")}
	if _, err := Build(src, fixtureOptions(Period24h)); err == nil {
		t.Fatal("a failing coverage query was ignored")
	}
}
