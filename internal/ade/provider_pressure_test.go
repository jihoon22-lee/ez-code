package ade

import (
	"testing"
	"time"
)

func TestFullStallTime(t *testing.T) {
	for _, tt := range []struct {
		data string
		want time.Duration
	}{
		{"some avg10=87.15 total=987654321\nfull avg10=12.5 avg60=0.0 avg300=5.6 total=1500021\n", 1500021 * time.Microsecond},
		{"\nfull  total=0  avg10=0.00", 0},
		{"some total=987654321\n", -1},
		{"full avg10=75.00", -1},
		{"full total=-10", -1},
		{"full total=123ms", -1},
		{"full total=18446744073709551615", -1},
		{"", -1},
	} {
		if got := fullStallTime([]byte(tt.data)); got != tt.want {
			t.Errorf("fullStallTime(%q) = %v, want %v", tt.data, got, tt.want)
		}
	}
}

func TestBusyProviderStallAllowance(t *testing.T) {
	const sec = time.Second
	for _, tt := range []struct {
		name       string
		start, end hostStalls
		extra      time.Duration
	}{
		{"no pressure", hostStalls{}, hostStalls{}, 0},
		{"less than a health timeout", hostStalls{}, hostStalls{19 * sec, 19 * sec}, 0},
		{"one health timeout", hostStalls{}, hostStalls{20 * sec, 0}, 20 * sec},
		{"overlap", hostStalls{sec, 5 * sec}, hostStalls{71 * sec, 85 * sec}, 80 * sec},
		{"no IO counter", hostStalls{0, -1}, hostStalls{35 * sec, 2 * time.Hour}, 35 * sec},
		{"unavailable", hostStalls{-1, -1}, hostStalls{time.Hour, time.Hour}, 0},
		{"reset or lost", hostStalls{50 * sec, 30 * sec}, hostStalls{30 * sec, -1}, 0},
		{"bounded", hostStalls{}, hostStalls{115 * sec, 120 * sec}, 90 * sec},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var window providerStalls
			read := func() hostStalls { return tt.start }
			if limit := window.busyLimit(0, 60*sec, read); limit != 3*time.Minute {
				t.Fatal("an initial reading bought extra time")
			}
			if limit := window.busyLimit(0, 180*sec, func() hostStalls { return tt.end }); limit != 180*sec+tt.extra {
				t.Errorf("limit = %v, want %v", limit, 180*sec+tt.extra)
			}
		})
	}
}

func TestBusyProviderStallsStayWithinOneSilence(t *testing.T) {
	const sec = time.Second
	var window providerStalls
	reads := 0
	var elapsed time.Duration
	sample := func() hostStalls {
		reads++
		return hostStalls{elapsed, elapsed}
	}
	expired := func(event int64, silent time.Duration) bool {
		return silent >= window.busyLimit(event, silent, sample)
	}
	if expired(4, 60*sec) || expired(4, 140*sec) || reads != 1 {
		t.Fatal("expected just one baseline before the normal limit")
	}
	elapsed = 120 * sec
	if expired(4, 185*sec) || expired(4, 269*sec) || !expired(4, 270*sec) {
		t.Fatal("sustained stalls must protect a response for at most another 90 seconds")
	}
	if expired(5, 60*sec) || !expired(5, 180*sec) {
		t.Fatal("a new event must discard the earlier pressure window")
	}
	if expired(6, 150*sec) {
		t.Fatal("ended before the ordinary limit")
	}
	elapsed += time.Hour
	if limit := window.busyLimit(6, 180*sec, sample); limit != 210*sec {
		t.Fatalf("counted stalls outside the measured interval: %v", limit)
	}
}
