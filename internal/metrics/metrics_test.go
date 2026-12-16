package metrics

import (
	"errors"
	"testing"
	"time"
)

type statusErr int

func (e statusErr) Error() string   { return "status" }
func (e statusErr) StatusCode() int { return int(e) }

func TestSummarisesPercentilesAndErrors(t *testing.T) {
	r := New()
	for i := 1; i <= 100; i++ {
		var err error
		if i%25 == 0 {
			err = statusErr(500)
		}
		r.Observe("login", time.Duration(i)*time.Millisecond, err)
	}
	r.Observe("login", 0, errors.New("dial tcp: connection refused"))
	snapshot := r.Snapshot()
	op := snapshot.Ops[0]
	if op.Count != 101 || op.Errors != 5 || op.P50Ms != 50 || op.P95Ms != 95 || op.MaxMs != 100 {
		t.Fatalf("summary %+v", op)
	}
	if op.ErrorKind["HTTP 500"] != 4 || op.ErrorKind["dial tcp: connection refused"] != 1 {
		t.Fatalf("error kinds %v", op.ErrorKind)
	}
	if snapshot.Requests != 101 || snapshot.Errors != 5 {
		t.Fatalf("totals %d/%d", snapshot.Requests, snapshot.Errors)
	}
}
