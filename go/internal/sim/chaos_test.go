package sim

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dronewatch/internal/platform/clock"
)

// chaosRun sends one request per simulated second for dur through a ChaosTransport with a fixed
// seed, and returns each outcome ('.' delivered, 'l' response lost, 'o' outage) and how many
// requests reached the server.
func chaosRun(t *testing.T, dur time.Duration) (string, int64) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		hits.Add(1)
	}))
	defer srv.Close()
	clk := clock.NewFake(t0)
	c := &http.Client{Transport: NewChaosTransport(srv.Client().Transport, clk, rand.New(rand.NewPCG(1, 2)))}

	var b strings.Builder
	for range int(dur / time.Second) {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/ingest", strings.NewReader(`{}`))
		resp, err := c.Do(req)
		switch {
		case err == nil:
			_ = resp.Body.Close()
			b.WriteByte('.')
		case errors.Is(err, errResponseLost):
			b.WriteByte('l')
		case errors.Is(err, errOutage):
			b.WriteByte('o')
		default:
			t.Fatal(err)
		}
		clk.Advance(time.Second)
	}
	return b.String(), hits.Load()
}

func TestChaosOutagesAndLostResponses(t *testing.T) {
	out, hits := chaosRun(t, 10*time.Minute)

	// A lost response means the server did handle the request; an outage means it never saw it.
	if want := int64(len(out) - strings.Count(out, "o")); hits != want {
		t.Errorf("server saw %d requests; want %d (everything but the outages)", hits, want)
	}
	lost := strings.Count(out, "l")
	if lost < len(out)/20 || lost > len(out)/5 {
		t.Errorf("%d of %d responses lost; want about 10%%", lost, len(out))
	}

	// Outages: 30 s in every 3 minutes. Over 10 minutes that is three whole ones, and the cycle
	// may cut a fourth at either end.
	var outages []int
	whole := 0
	for _, run := range strings.FieldsFunc(out, func(r rune) bool { return r != 'o' }) {
		outages = append(outages, len(run))
		if len(run) == 30 {
			whole++
		}
	}
	if whole < 3 || len(outages) > 4 || strings.Count(out, "o") > 4*30 {
		t.Errorf("outages of %v s; want 30 s every 3 minutes", outages)
	}

	if again, _ := chaosRun(t, 10*time.Minute); again != out {
		t.Error("the same seed gave a different sequence of faults")
	}
}
