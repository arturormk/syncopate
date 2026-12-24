package sound

import (
	"math"
	"math/rand/v2"
)

const rate = 22050 // samples per second, mono

// voice is a note sounding: two-operator FM, like the sound cards of old, or
// noise.
type voice struct {
	freq, amp float64
	decay     float64 // seconds to fall to 1/e
	ratio     float64 // of the modulator's frequency to the note's
	bright    float64 // depth of the modulation, which fades faster than the note
	drop      float64 // how far the pitch starts above the note, for drums
	noise     bool

	t, phase float64
}

func (v *voice) next(rnd *rand.Rand) float64 {
	v.t += 1.0 / rate
	env := v.amp * math.Exp(-v.t/v.decay) * min(1, v.t/0.002) // a soft attack doesn't click
	if v.noise {
		return env * (2*rnd.Float64() - 1)
	}
	v.phase += v.freq * (1 + v.drop*math.Exp(-v.t/0.02)) / rate
	mod := v.bright * math.Exp(-v.t/(v.decay/3)) * math.Sin(2*math.Pi*v.phase*v.ratio)
	return env * math.Sin(2*math.Pi*v.phase+mod)
}

func (v *voice) over() bool { return v.t > 7*v.decay }

// band plays an endless tune. It never ends nor quite repeats, because the
// listener may be there for hours.
type band struct {
	rnd    *rand.Rand
	voices []voice
	bpm    float64
	beat   float64 // progress within the present step, 0 to 1
	step   int     // steps of the rhythm started so far
	rhythm int     // index in rhythms
	melody int     // position in the scale
}

func newBand(seed uint64) *band {
	return &band{rnd: rand.New(rand.NewPCG(seed, seed)), beat: 1, melody: 5}
}

var scale = []int{0, 3, 5, 7, 10} // minor pentatonic: no two notes clash

func freq(note int) float64 { return 440 * math.Pow(2, float64(note-69)/12) }

// at is what an instrument does in a step, '.' being nothing.
func at(line string, i int) byte {
	if line == "" {
		return '.'
	}
	return line[i]
}

// play starts the notes of the next step.
func (b *band) play() {
	r := &rhythms[b.rhythm]
	bar, i := b.step/len(r.tune), b.step%len(r.tune)
	chord := r.chords[bar%len(r.chords)]
	add := func(v voice) { b.voices = append(b.voices, v) }
	b.step++
	if at(r.kick, i) == 'x' {
		add(voice{freq: 48, amp: 0.30, decay: 0.12, drop: 2.5})
	}
	if at(r.snare, i) == 'x' {
		add(voice{noise: true, amp: 0.09, decay: 0.07})
		add(voice{freq: 185, amp: 0.10, decay: 0.05, drop: 0.5})
	}
	if at(r.rim, i) == 'x' {
		add(voice{freq: 1250, amp: 0.05, decay: 0.03, ratio: 1.5, bright: 0.8})
	}
	switch at(r.hat, i) {
	case 'x':
		add(voice{noise: true, amp: 0.025, decay: 0.02})
	case 'o':
		add(voice{noise: true, amp: 0.025, decay: 0.08})
	}
	if above, ok := map[byte]int{'1': 0, '5': 7, '8': 12}[at(r.bass, i)]; ok {
		add(voice{freq: freq(chord.root + above), amp: 0.16, decay: 0.3, ratio: 1, bright: 1.2})
	}
	if at(r.chord, i) == 'x' {
		for _, above := range []int{0, chord.third, 7} {
			add(voice{freq: freq(chord.root + 12 + above), amp: 0.035, decay: 0.12, ratio: 2, bright: 1})
		}
	}
	// The melody wanders, and leaves gaps.
	if at(r.tune, i) == 'x' && b.rnd.Float64() < 0.6 {
		b.melody += b.rnd.IntN(5) - 2
		b.melody = max(0, min(b.melody, 2*len(scale)))
		note := 57 + 12*(b.melody/len(scale)) + scale[b.melody%len(scale)]
		add(voice{freq: freq(note), amp: 0.07 + 0.04*b.rnd.Float64(), decay: 0.35, ratio: 4, bright: 0.7})
	}
}

// change goes to the start of another rhythm.
func (b *band) change(rhythm int) {
	if rhythm != b.rhythm {
		b.rhythm, b.step = rhythm, 0
	}
}

// fill renders the next samples at a tempo in beats per minute. At 0 no more
// notes start, and those sounding fade.
func (b *band) fill(out []int16, bpm float64) {
	if bpm > 0 && b.bpm == 0 {
		b.bpm = bpm
	}
	for i := range out {
		if bpm > 0 {
			b.bpm += (bpm - b.bpm) / rate // speed up and slow down over a second
			b.beat += b.bpm / 60 * float64(rhythms[b.rhythm].beat) / rate
			if b.beat >= 1 {
				b.beat--
				b.play()
			}
		}
		var sum float64
		for j := range b.voices {
			sum += b.voices[j].next(b.rnd)
		}
		out[i] = int16(math.Tanh(sum) * math.MaxInt16)
	}
	keep := b.voices[:0]
	for _, v := range b.voices {
		if !v.over() {
			keep = append(keep, v)
		}
	}
	b.voices = keep
}
