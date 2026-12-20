package intentmap

import (
	"context"
	"fmt"
	"testing"
)

func TestObservationLimitAboveDefault(t *testing.T) {
	const limit = DefaultMaxObservations + 3
	d := New(Options{MaxObservations: limit})
	for i := limit; i >= 0; i-- {
		d.addLocked(Observation{Kind: KindInterface, Name: fmt.Sprintf("service-%05d", i), Path: "service.go"})
	}
	report, err := d.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Observations) != limit || report.Coverage.Omissions["observation_limit"] != 1 || report.Coverage.Status != "partial" {
		t.Fatalf("unexpected retention or coverage: %+v", report.Coverage)
	}
	if report.Observations[0].Name != "service-00000" || report.Observations[limit-1].Name != fmt.Sprintf("service-%05d", limit-1) {
		t.Fatal("retained observations are not the deterministic lowest-ranked subset")
	}
}

func TestObservationLimitNormalization(t *testing.T) {
	for _, tc := range []struct{ requested, want int }{
		{0, DefaultMaxObservations}, {-1, DefaultMaxObservations},
		{1, 1}, {MaxObservations, MaxObservations}, {MaxObservations + 1, MaxObservations},
	} {
		if got := New(Options{MaxObservations: tc.requested}).maxObs; got != tc.want {
			t.Errorf("limit %d: got %d, want %d", tc.requested, got, tc.want)
		}
	}
}
