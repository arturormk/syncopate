package sound

// rhythm is one bar for each instrument, a character per step, and the chords
// it goes through, a bar each. An empty line is an instrument that rests.
type rhythm struct {
	name   string
	beat   int // steps in a beat: 4, or 3 for a swinging one
	kick   string
	snare  string
	rim    string
	hat    string // x closed, o open
	bass   string // 1 the chord's root, 5 its fifth, 8 its octave
	chord  string
	tune   string // where the melody may play
	chords []chord
}

type chord struct{ root, third int } // a MIDI note, and semitones above it

// All of the key of C major or A minor, so that the melody's scale fits them.
var (
	am = chord{45, 3}
	c  = chord{48, 4}
	dm = chord{38, 3}
	f  = chord{41, 4}
	g  = chord{43, 4}
)

var rhythms = []rhythm{
	{
		name:   "Clave",
		beat:   4,
		kick:   "x.....x.x.......",
		rim:    "x..x..x...x.x...",
		hat:    "..x...x...x...x.",
		bass:   "1.....1...1.....",
		tune:   "x..x..x.x.x.x.x.",
		chords: []chord{am, am, am, am, f, f, g, g},
	},
	{
		name:   "Rock",
		beat:   4,
		kick:   "x.......x.x.....",
		snare:  "....x.......x...",
		hat:    "x.x.x.x.x.x.x.x.",
		bass:   "1.1.1.1.1.1.1.1.",
		chord:  "x.....x.........",
		tune:   "x...x.x.x.x.x...",
		chords: []chord{c, c, f, g},
	},
	{
		name:   "Disco",
		beat:   4,
		kick:   "x...x...x...x...",
		snare:  "....x.......x...",
		hat:    "x.o.x.o.x.o.x.o.",
		bass:   "1.8.1.8.1.8.1.8.",
		chord:  "...x..x....x..x.",
		tune:   "x..x..x...x.x...",
		chords: []chord{am, dm, g, c},
	},
	{
		name:   "Reggae",
		beat:   4,
		kick:   "........x.......", // the "one drop": nothing on the first beat
		rim:    "........x.......",
		hat:    "x.x.x.x.x.x.x.xx",
		bass:   "1..1..5...1.5...",
		chord:  "..x...x...x...x.",
		tune:   "x.....x...x...x.",
		chords: []chord{am, am, g, f},
	},
	{
		name:   "Bossa nova",
		beat:   4,
		kick:   "x..xx..xx..xx..x",
		rim:    "x..x..x...x..x..",
		hat:    "x.x.x.x.x.x.x.x.",
		bass:   "1.....5.5.....1.",
		chord:  "x..x...x..x..x..",
		tune:   "x..x..x...x..x..",
		chords: []chord{dm, g, c, am},
	},
	{
		name:   "Swing",
		beat:   3,
		kick:   "x.....x.....",
		snare:  "........x...",
		hat:    "x..o.xx..o.x",
		bass:   "1..5..8..5..",
		chord:  "..x.....x...",
		tune:   "x.xx.x..xx.x",
		chords: []chord{am, dm, g, c},
	},
	{
		name:   "Waltz",
		beat:   4,
		kick:   "x...........",
		hat:    "....x...x...",
		bass:   "1...........",
		chord:  "....x...x...",
		tune:   "x...x.x.x...",
		chords: []chord{c, am, f, g},
	},
}

// Rhythms are the names of those available, the first being the default.
func Rhythms() []string {
	names := make([]string, len(rhythms))
	for i, r := range rhythms {
		names[i] = r.name
	}
	return names
}
