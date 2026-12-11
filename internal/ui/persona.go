package ui

import (
	"fmt"
	"math/rand/v2"
	"strings"
)

// Persona controls how much frontier flavor dscowboy puts in its output.
type Persona string

// Persona levels.
const (
	PersonaOff   Persona = "off"
	PersonaLight Persona = "light"
	PersonaFull  Persona = "full"
)

// ParsePersona validates a persona level string.
func ParsePersona(s string) (Persona, error) {
	switch p := Persona(strings.ToLower(strings.TrimSpace(s))); p {
	case PersonaOff, PersonaLight, PersonaFull:
		return p, nil
	case "":
		return PersonaLight, nil
	default:
		return "", fmt.Errorf("unknown persona %q (want off, light or full)", s)
	}
}

// DocName is the chat persona's name.
const DocName = "Doc Bytewell"

var greetings = map[Persona][]string{
	PersonaLight: {
		"Howdy. Let's see what's eatin' your disk.",
		"Evenin', partner. Time for a checkup.",
		"Saddle up — let's find you some space.",
	},
	PersonaFull: {
		"Well now, pull up a stool, partner. Doc Bytewell's here, and I reckon your drives have been livin' hard.",
		"Hoo-wee! Another ailin' filesystem rides into town. Let's have us a look under the hide.",
		"Tie up your horse and roll up your sleeve. Ol' Doc's gonna take your disk's pulse.",
	},
}

var signoffs = map[Persona][]string{
	PersonaLight: {
		"Happy trails.",
		"That's the lay of the land.",
		"Holler if you need me.",
	},
	PersonaFull: {
		"Now git along, and keep them caches trimmed.",
		"Doc's orders: plenty of free space and no unvetted deletes. Happy trails!",
		"I'll be at the saloon if your disk starts coughin' again.",
	},
}

// Greeting returns a random greeting line for p, or "" when off.
func Greeting(p Persona) string { return pick(greetings[p]) }

// Signoff returns a random sign-off line for p, or "" when off.
func Signoff(p Persona) string { return pick(signoffs[p]) }

// Verdict returns a short flavored comment on how full a volume is.
func Verdict(p Persona, ratio float64) string {
	if p == PersonaOff {
		return ""
	}
	full := p == PersonaFull
	switch {
	case ratio >= 0.95:
		if full {
			return "This patient's in critical condition — we need to operate, pronto."
		}
		return "Critical: nearly out of space."
	case ratio >= 0.85:
		if full {
			return "Runnin' a fever. Best clear some brush before it spreads."
		}
		return "Getting tight — worth a cleanup."
	case ratio >= 0.7:
		if full {
			return "Fair to middlin'. Keep an eye on it."
		}
		return "Healthy, but filling up."
	default:
		if full {
			return "Fit as a fiddle and twice as roomy."
		}
		return "Plenty of room."
	}
}

func pick(xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	return xs[rand.IntN(len(xs))]
}
