package ui

import "fmt"

var flavors = map[string]map[Persona][]string{
	"junk-found": {
		PersonaLight: {"Found %s of reclaimable space."},
		PersonaFull: {
			"Well I'll be — %s of tumbleweeds blowin' around in there.",
			"Got %s of dead weight slowin' your wagon, partner.",
		},
	},
	"nothing-found": {
		PersonaLight: {"Clean as a whistle."},
		PersonaFull:  {"Not a speck of dust on this range. Clean as a fresh-swept saloon."},
	},
	"dupes-found": {
		PersonaLight: {"%s is spent on duplicate copies."},
		PersonaFull:  {"Seein' double! %s of identical twins hogging the bunkhouse."},
	},
	"applied": {
		PersonaLight: {"Freed about %s. Happy trails."},
		PersonaFull: {
			"Operation's a success — %s back in your saddlebags.",
			"Yeehaw! Rustled up %s of free space.",
		},
	},
	"scan-done": {
		PersonaLight: {""},
		PersonaFull:  {"Here's the lay of the land, partner."},
	},
}

// Flavor returns a persona line for kind with args, or "" when off.
func Flavor(p Persona, kind string, args ...any) string {
	if p == PersonaOff {
		return ""
	}
	line := pick(flavors[kind][p])
	if line == "" {
		return ""
	}
	if len(args) > 0 {
		return fmt.Sprintf(line, args...)
	}
	return line
}
