package main

import (
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
)

func TestScrollPhysicsSlowVsFastTouchpad(t *testing.T) {
	var s scrollPhysics
	target := new(int)
	var ops op.Ops
	now := time.Unix(1000, 0)
	gtx := layout.Context{
		Ops:    &ops,
		Now:    now,
		Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2},
	}

	// Slow touchpad movement: 2 dp every 16ms = 125 dp/s -> pure 1x gain, 2x HiDPI scale.
	evT := 100 * time.Millisecond
	s.applyForOS("linux", gtx, target, f32.Pt(0, 2), evT)
	evT += 16 * time.Millisecond
	gtx.Now = now.Add(16 * time.Millisecond)
	slow := s.applyForOS("linux", gtx, target, f32.Pt(0, 2), evT)
	if slow.Y != 4 {
		t.Fatalf("slow touchpad delta = %v, want 4 (1x gain * 2x PxPerDp)", slow.Y)
	}

	// Fast touchpad flick: 25 dp every 10ms = 2500 dp/s -> accelerated well above 2x PxPerDp.
	s.stop()
	s.lastEv = 0
	evT = 500 * time.Millisecond
	var fast f32.Point
	for i := 0; i < 6; i++ {
		gtx.Now = now.Add(time.Duration(i*10) * time.Millisecond)
		fast = s.applyForOS("linux", gtx, target, f32.Pt(0, 25), evT)
		evT += 10 * time.Millisecond
	}
	if fast.Y <= 100 { // unaccelerated at 2x would be 50px; accelerated should be >100px
		t.Fatalf("fast touchpad delta = %v, want > 100", fast.Y)
	}
}

func TestScrollPhysicsMouseWheelNotAccelerated(t *testing.T) {
	var s scrollPhysics
	target := new(int)
	var ops op.Ops
	gtx := layout.Context{
		Ops:    &ops,
		Now:    time.Unix(1000, 0),
		Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2},
	}
	got := s.applyForOS("linux", gtx, target, f32.Pt(0, 150), 200*time.Millisecond)
	if got.Y != 300 {
		t.Fatalf("mouse wheel delta = %v, want 300 (no touchpad acceleration)", got.Y)
	}
	if s.velY != 0 {
		t.Fatalf("mouse wheel should not arm coasting, velY=%v", s.velY)
	}
}

func TestScrollPhysicsCoastingGlidesAndStops(t *testing.T) {
	var s scrollPhysics
	target := new(int)
	var ops op.Ops
	t0 := time.Unix(1000, 0)
	mkGtx := func(at time.Time) layout.Context {
		ops.Reset()
		return layout.Context{
			Ops:    &ops,
			Now:    at,
			Metric: unit.Metric{PxPerDp: 2, PxPerSp: 2},
		}
	}

	// Perform a fast downward flick.
	evT := 100 * time.Millisecond
	for i := 0; i < 6; i++ {
		at := t0.Add(time.Duration(i*10) * time.Millisecond)
		s.applyForOS("linux", mkGtx(at), target, f32.Pt(0, 20), evT)
		evT += 10 * time.Millisecond
	}

	vy := float32(100)
	maxVy := float32(100000)
	// Advance past armDelay (36ms) and step frames until coasting stops.
	at := t0.Add(100 * time.Millisecond)
	s.tickForOS("linux", mkGtx(at), target, &vy, maxVy)
	if !s.coasting {
		t.Fatal("expected coasting to start after fast flick")
	}
	startVy := vy
	for i := 0; i < 120 && s.coasting; i++ {
		at = at.Add(16 * time.Millisecond)
		s.tickForOS("linux", mkGtx(at), target, &vy, maxVy)
	}
	if vy <= startVy+200 {
		t.Fatalf("coasting barely moved: %v -> %v", startVy, vy)
	}
	if s.coasting {
		t.Fatal("coasting did not decelerate to a stop")
	}
}
