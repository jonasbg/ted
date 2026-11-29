package main

import (
	"math"
	"runtime"
	"time"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
)

// scrollScale converts Gio pointer.Scroll deltas to physical pixels.
// Gio's macOS backend already multiplies scroll deltas by the backing scale,
// while Gio's Wayland backend delivers wl_pointer.axis in logical surface units (dp).
func scrollScale(gtx layout.Context) float32 {
	if runtime.GOOS == "linux" && gtx.Metric.PxPerDp > 0 {
		return gtx.Metric.PxPerDp
	}
	return 1
}

func scrollDelta(gtx layout.Context, d f32.Point) f32.Point {
	s := scrollScale(gtx)
	return f32.Point{X: d.X * s, Y: d.Y * s}
}

// scrollPhysics adds velocity-based acceleration and smooth coasting for
// Linux/Wayland touchpads, where libinput sends linear 1:1 deltas and Gio's
// built-in fling under-triggers on HiDPI displays.
type scrollPhysics struct {
	target    any
	lastEv    time.Duration // hardware timestamp from pointer.Event.Time
	lastAt    time.Time     // frame time when last touchpad scroll arrived
	lastTick  time.Time     // frame time of last coast step
	speedDp   float32       // smoothed finger speed in dp/s
	velY      float32       // coast velocity in physical px/s
	coasting  bool
	gioFling  bool // true while receiving Gio's synthetic fling events (e.Time unchanged)
}

func (s *scrollPhysics) stop() {
	s.velY = 0
	s.speedDp = 0
	s.coasting = false
	s.gioFling = false
	s.lastAt = time.Time{}
	s.lastTick = time.Time{}
}

// apply scales raw scroll deltas to physical pixels and, for Linux touchpad
// gestures, applies smooth velocity-based acceleration and tracks fling velocity.
func (s *scrollPhysics) apply(gtx layout.Context, target any, raw f32.Point, evTime time.Duration) f32.Point {
	return s.applyForOS(runtime.GOOS, gtx, target, raw, evTime)
}

func (s *scrollPhysics) applyForOS(goos string, gtx layout.Context, target any, raw f32.Point, evTime time.Duration) f32.Point {
	scale := float32(1)
	if goos == "linux" && gtx.Metric.PxPerDp > 0 {
		scale = gtx.Metric.PxPerDp
	}
	d := f32.Point{X: raw.X * scale, Y: raw.Y * scale}
	if goos != "linux" || evTime == 0 {
		return d
	}

	// Discrete mouse wheel notches on Wayland arrive with |raw| >= 100
	// (Gio multiplies axis by discreteScale=10). Leave them unaccelerated.
	if abs32(raw.X) >= 80 || abs32(raw.Y) >= 80 {
		s.stop()
		return d
	}

	if s.target != target {
		s.stop()
		s.target = target
	}

	// Gio's Wayland fling replays pointer.Scroll with the last hardware timestamp
	// unchanged. Boost it to match our accelerated feel without feeding it back
	// into the finger velocity estimator.
	if s.lastEv != 0 && evTime == s.lastEv {
		s.gioFling = true
		s.coasting = false
		s.velY = 0
		return f32.Point{X: d.X, Y: d.Y * 1.6}
	}

	dt := float32(0)
	if s.lastEv != 0 && evTime > s.lastEv {
		dt = float32((evTime - s.lastEv).Seconds())
	}
	s.lastEv = evTime
	s.lastAt = gtx.Now
	s.coasting = false
	s.gioFling = false

	// Reset gesture state if there was a pause or direction reversal.
	if dt <= 0 || dt > 0.12 || (s.velY != 0 && (raw.Y > 0) != (s.velY > 0)) {
		s.speedDp = 0
		s.velY = 0
	} else {
		if dt < 0.004 {
			dt = 0.004
		}
		instSpeed := abs32(raw.Y) / dt
		if s.speedDp == 0 {
			s.speedDp = instSpeed
		} else {
			s.speedDp = s.speedDp*0.6 + instSpeed*0.4
		}
	}

	gain := touchpadGain(s.speedDp)
	out := f32.Point{X: d.X * gain, Y: d.Y * gain}
	if dt > 0 && dt <= 0.12 {
		instVel := out.Y / dt
		if s.velY == 0 {
			s.velY = instVel
		} else {
			s.velY = s.velY*0.55 + instVel*0.45
		}
	}
	return out
}

// touchpadGain maps finger scroll speed (in dp/s) to a multiplier.
// Slow scrolling stays 1:1 for line-level precision; fast flicks ramp up smoothly.
func touchpadGain(speedDp float32) float32 {
	const (
		loSpeed = 250  // dp/s: below this, pure 1:1 tracking
		hiSpeed = 1600 // dp/s: full acceleration
		maxAdd  = 2.5  // up to 3.5x on fast flicks
	)
	if speedDp <= loSpeed {
		return 1
	}
	t := (speedDp - loSpeed) / (hiSpeed - loSpeed)
	if t > 1 {
		t = 1
	}
	return 1 + maxAdd*t*t
}

// tick advances smooth touchpad coasting after a fast flick on Linux.
func (s *scrollPhysics) tick(gtx layout.Context, target any, vy *float32, maxVy float32) {
	s.tickForOS(runtime.GOOS, gtx, target, vy, maxVy)
}

func (s *scrollPhysics) tickForOS(goos string, gtx layout.Context, target any, vy *float32, maxVy float32) {
	if goos != "linux" || s.target != target || s.gioFling || s.lastAt.IsZero() {
		return
	}
	scale := max(float32(1), gtx.Metric.PxPerDp)
	minCoastVel := 450 * scale
	stopVel := 30 * scale

	if !s.coasting {
		if abs32(s.velY) < minCoastVel {
			return
		}
		// Wait briefly after the last finger event so we don't coast during a swipe
		// or overlap with Gio's own fling if it kicks in.
		const armDelay = 36 * time.Millisecond
		elapsed := gtx.Now.Sub(s.lastAt)
		if elapsed < armDelay {
			gtx.Execute(op.InvalidateCmd{At: s.lastAt.Add(armDelay)})
			return
		}
		s.coasting = true
		s.lastTick = gtx.Now
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(8 * time.Millisecond)})
		return
	}

	dt := float32(gtx.Now.Sub(s.lastTick).Seconds())
	s.lastTick = gtx.Now
	if dt <= 0 {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(8 * time.Millisecond)})
		return
	}
	if dt > 0.05 {
		dt = 0.05
	}
	next := *vy + s.velY*dt
	clamped := max(0, min(maxVy, next))
	*vy = clamped
	if clamped != next {
		s.stop()
		return
	}
	// Exponential decay gives a natural ~0.6s glide.
	s.velY *= float32(math.Exp(-4.5 * float64(dt)))
	if abs32(s.velY) < stopVel {
		s.stop()
		return
	}
	gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(8 * time.Millisecond)})
}
