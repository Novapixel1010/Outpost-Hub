// Command rivgen writes Outpost Hub's built-in Rive animations. They're
// generated rather than drawn in the Rive editor so they're small,
// reviewable and reproducible. From the repository root:
//
//	go run ./tools/rivgen web/rive
//
// Header badges (the Rive theme packs), 48×48, the logo's 32×32 tile
// centred so a "ping" ring can grow past it. State machine "status",
// bool inputs:
//
//   - hover: the tile lifts slightly and pings faster.
//   - warning: the tile changes colour, e.g. when Caddy can't be reached.
//
// Files: outpost.riv (pack "default", the blue logo) and
// outpost-halloween.riv (pack "halloween", pumpkin and purple).
//
// Card characters, 64×64, drawn above a card's top edge: they rise from
// the artboard's bottom edge (the card's top edge) and peek over it.
// State machine "card", bool input:
//
//   - active: shown while true (on hover/focus, or always), hidden when
//     false.
//
// Files: cards/movie-watcher.riv (a popcorn-eating movie fan, for a
// Movies or Jellyfin card) and cards/ghost.riv.
//
// Custom .riv files uploaded in Edit mode can use the same state machine
// and input names to get the same behaviour.
package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./tools/rivgen <web/rive folder>")
		os.Exit(2)
	}
	files := Files()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(os.Args[1], filepath.FromSlash(name))
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err == nil {
			err = os.WriteFile(path, files[name], 0o644)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "rivgen:", err)
			os.Exit(1)
		}
		fmt.Println(path, len(files[name]), "bytes")
	}
}

// Files returns every built-in animation, keyed by its path under web/rive.
func Files() map[string][]byte {
	return map[string][]byte{
		"outpost.riv":             Badge(blueBadge),
		"outpost-halloween.riv":   Badge(halloweenBadge),
		"cards/movie-watcher.riv": MovieWatcher(),
		"cards/ghost.riv":         Ghost(),
	}
}

// ---- header badges ----

type badgeColors struct {
	tile, house, ping, warn uint32 // ARGB
}

var (
	blueBadge      = badgeColors{tile: 0xFF3F6FD8, house: 0xFFFFFFFF, ping: 0xFF3F6FD8, warn: 0xFFC9820F}
	halloweenBadge = badgeColors{tile: 0xFFE8741C, house: 0xFF2B1A3D, ping: 0xFF8E5BD0, warn: 0xFFB3261E}
)

// Badge is the header badge: the logo's tile and house, as in
// static/icons/outpost.svg.
func Badge(c badgeColors) []byte {
	f := newFile()
	f.artboard("Badge", 48, 48, false)
	// The badge group; hover lifts and grows it.
	badge := f.node("badge", 0, 24, 24)
	// The house, centred, over the tile.
	f.polygon("house", badge, c.house,
		[2]float64{0, -10}, [2]float64{10, -2}, [2]float64{10, 10}, [2]float64{3, 10}, [2]float64{3, 3},
		[2]float64{-3, 3}, [2]float64{-3, 10}, [2]float64{-10, 10}, [2]float64{-10, -2})
	_, tileColor := f.shape("tile", badge, 0, 0, tRectangle, 32, 32, 8, c.tile)
	// The ping ring, outside the badge group so it doesn't lift.
	ping := f.comp(tShape, p(pName, "ping"), p(pParentID, 0), p(pX, 24.0), p(pY, 24.0), p(pOpacity, 0.0))
	f.path(ping, tRectangle, 32, 32, 8)
	stroke := f.comp(tStroke, p(pParentID, ping), p(pThickness, 1.5))
	pingColor := f.comp(tSolidColor, p(pParentID, stroke), p(pColor, c.ping))
	ease := f.ease()

	pingKeys := func(end int) {
		f.keys(ping, -1,
			keyed{pScaleX, []kf{{0, 1}, {end, 1.45}}},
			keyed{pScaleY, []kf{{0, 1}, {end, 1.45}}},
			keyed{pOpacity, []kf{{0, 0.6}, {end, 0}}})
	}
	// 0 idle: a slow ping every four seconds.
	f.anim("idle", 240, 1)
	pingKeys(90)
	// 1 hover: lifted, quicker pings.
	f.anim("hover", 72, 1)
	f.keys(badge, ease,
		keyed{pY, []kf{{0, 22.5}}},
		keyed{pScaleX, []kf{{0, 1.06}}},
		keyed{pScaleY, []kf{{0, 1.06}}})
	pingKeys(60)
	// 2 ok / 3 warn: the tile and ping colour.
	f.anim("ok", 1, 0)
	f.colorKey(tileColor, c.tile)
	f.colorKey(pingColor, c.ping)
	f.anim("warn", 1, 0)
	f.colorKey(tileColor, c.warn)
	f.colorKey(pingColor, c.warn)

	f.stateMachine("status", "hover", "warning")
	f.toggleLayer("motion", 0, 1, 0, 200, 250)
	f.toggleLayer("tone", 2, 3, 1, 400, 400)
	return f.bytes()
}

// ---- card characters ----

const (
	cardSize = 64.0
	shownY   = 34.0          // where a character's head sits when shown
	hiddenY  = shownY + 60.0 // below the bottom edge, out of sight
)

// cardMachine writes the "card" state machine: animation 0 is the hidden
// pose, 1 the shown loop; "active" switches between them. The switch
// mixes the two, which is what makes the character rise and sink.
func cardMachine(f *file) {
	f.stateMachine("card", "active")
	f.toggleLayer("pop", 0, 1, 0, 320, 240)
}

// MovieWatcher is a round, popcorn-eating movie fan whose eyes follow the
// film.
func MovieWatcher() []byte {
	const (
		skin    = 0xFFF6C453
		ink     = 0xFF1F2430
		white   = 0xFFFFFFFF
		red     = 0xFFD93A3A
		popcorn = 0xFFFFF4D6
	)
	f := newFile()
	f.artboard("MovieWatcher", cardSize, cardSize, true)
	char := f.node("character", 0, 32, hiddenY)

	// The popcorn bucket, held in front, with puffs on top.
	bucket := f.node("popcorn", char, -15, 15)
	for i, x := range []float64{-4, 0, 4} {
		f.shape(fmt.Sprintf("puff%d", i), bucket, x, -9-float64(i%2), tEllipse, 7, 6, 0, popcorn)
	}
	f.shape("stripe1", bucket, -3, 0, tRectangle, 3, 16, 0, white)
	f.shape("stripe2", bucket, 3, 0, tRectangle, 3, 16, 0, white)
	f.shape("bucket", bucket, 0, 0, tRectangle, 14, 16, 2, red)

	// Eyes: pupils in a "gaze" group that moves as if watching a film.
	gaze := f.node("gaze", char, 0, -4)
	f.shape("pupilL", gaze, -6, 0.5, tEllipse, 4.5, 5, 0, ink)
	f.shape("pupilR", gaze, 6, 0.5, tEllipse, 4.5, 5, 0, ink)
	f.shape("eyeL", char, -6, -4, tEllipse, 9, 10, 0, white)
	f.shape("eyeR", char, 6, -4, tEllipse, 9, 10, 0, white)
	f.shape("mouth", char, 0, 7, tRectangle, 7, 2.5, 1.25, ink)
	f.shape("head", char, 0, 0, tEllipse, 34, 32, 0, skin)
	f.shape("body", char, 0, 22, tRectangle, 30, 34, 11, skin)
	ease := f.ease()

	// 0 hidden.
	f.anim("hidden", 1, 0)
	f.keys(char, -1, keyed{pY, []kf{{0, hiddenY}}})
	// 1 watching: a gentle bob, eyes following the action, a popcorn hop.
	f.anim("watch", 180, 1)
	f.keys(char, ease, keyed{pY, []kf{{0, shownY}, {90, shownY - 1.5}, {180, shownY}}})
	f.keys(gaze, ease, keyed{pX, []kf{{0, 0}, {25, -1.6}, {80, -1.6}, {105, 1.6}, {160, 1.6}, {180, 0}}})
	f.keys(bucket, ease, keyed{pY, []kf{{0, 15}, {120, 15}, {132, 12.5}, {144, 15}}})

	cardMachine(f)
	return f.bytes()
}

// Ghost is a friendly ghost that sways and blinks.
func Ghost() []byte {
	const (
		sheet   = 0xFFF3F4F8
		outline = 0xFF9AA3B5
		ink     = 0xFF2A2440
		blush   = 0xFFF4B6C2
	)
	f := newFile()
	f.artboard("Ghost", cardSize, cardSize, true)
	char := f.node("ghost", 0, 32, hiddenY)

	eyes := f.node("eyes", char, 0, -3)
	f.shape("eyeL", eyes, -6, 0, tEllipse, 5.5, 7.5, 0, ink)
	f.shape("eyeR", eyes, 6, 0, tEllipse, 5.5, 7.5, 0, ink)
	f.shape("mouth", char, 0, 7, tEllipse, 4.5, 5.5, 0, ink)
	f.shape("blushL", char, -11, 4, tEllipse, 5, 3, 0, blush)
	f.shape("blushR", char, 11, 4, tEllipse, 5, 3, 0, blush)

	// The sheet: a dome and straight sides running past the bottom edge,
	// one outline so it reads on light cards.
	sheetShape := f.comp(tShape, p(pName, "sheet"), p(pParentID, char))
	path := f.comp(tPointsPath, p(pParentID, sheetShape), p(pIsClosed, true))
	const r = 16.0
	for i := 0; i <= 16; i++ {
		a := math.Pi * float64(i) / 16
		x, y := math.Round(r*math.Cos(a)*100)/100, math.Round(-r*math.Sin(a)*100)/100
		f.comp(tStraightVertex, p(pParentID, path), p(pVertexX, x), p(pVertexY, y))
	}
	f.comp(tStraightVertex, p(pParentID, path), p(pVertexX, -r), p(pVertexY, 44.0))
	f.comp(tStraightVertex, p(pParentID, path), p(pVertexX, r), p(pVertexY, 44.0))
	fill := f.comp(tFill, p(pParentID, sheetShape))
	f.comp(tSolidColor, p(pParentID, fill), p(pColor, uint32(sheet)))
	stroke := f.comp(tStroke, p(pParentID, sheetShape), p(pThickness, 1.5))
	f.comp(tSolidColor, p(pParentID, stroke), p(pColor, uint32(outline)))
	ease := f.ease()

	// 0 hidden.
	f.anim("hidden", 1, 0)
	f.keys(char, -1, keyed{pY, []kf{{0, hiddenY}}})
	// 1 boo: sway, float and blink.
	f.anim("boo", 160, 1)
	f.keys(char, ease,
		keyed{pY, []kf{{0, shownY - 1}, {80, shownY - 3}, {160, shownY - 1}}},
		keyed{pRotation, []kf{{0, 0}, {40, 0.08}, {120, -0.08}, {160, 0}}})
	f.keys(eyes, -1, keyed{pScaleY, []kf{{0, 1}, {100, 1}, {105, 0.1}, {110, 1}}})

	cardMachine(f)
	return f.bytes()
}
