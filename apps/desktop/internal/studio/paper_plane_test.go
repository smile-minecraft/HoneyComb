package studio

import (
	"testing"

	"github.com/smile-minecraft/HoneyComb/pkg/protocol"
)

func TestPaperPlaneExchange(t *testing.T) {
	var f hiveFlights
	for _, status := range []protocol.WorkBeeStatus{protocol.WorkBeeStatusIdle, protocol.WorkBeeStatusBlocked, protocol.WorkBeeStatusPaused} {
		f.add(0, 0, true, "", status)
		f.add(30, 50, false, "", status)
	}
	if f.active || len(f.workers) > 0 {
		t.Fatal("inactive rooms must not fly")
	}
	f.add(0, 0, false, protocol.RunRoleLead, protocol.WorkBeeStatusRunning)
	f.add(100, 0, false, "", protocol.WorkBeeStatusRunning)
	f.add(0, 100, false, "", protocol.WorkBeeStatusReviewing)
	if !f.active || len(f.workers) != 2 {
		t.Fatal("missing active rooms")
	}
	a, b, u, reply := f.route(700)
	c, d, v, back := f.route(2500)
	if a != d || b != c || reply || !back || u != .5 || v != .5 {
		t.Fatal("expected reciprocal routes")
	}
	x, n := paperArc(a, b, u)
	y, m := paperArc(c, d, v)
	if x.y >= 0 || y.y <= 0 || n.x <= 0 || m.x >= 0 {
		t.Fatal("return path and heading must reverse")
	}
	if _, next, _, _ := f.route(3600); next != f.workers[1] {
		t.Fatal("worker rotation")
	}
}
