// Command rivgen writes Outpost Hub's default Rive animation, the header
// badge, as a .riv file. The file is generated rather than drawn in the
// Rive editor so that it is small, reviewable and reproducible:
//
//	go run ./tools/rivgen > web/static/rive/outpost.riv
//
// The badge is the same blue tile and house as static/icons/outpost.svg,
// on a 48×48 artboard so a "ping" ring can grow past the 32×32 tile. Its
// state machine "status" has two inputs that custom .riv files can also
// offer:
//
//   - hover (bool): the tile lifts slightly and pings faster.
//   - warning (bool): the tile turns amber, e.g. when Caddy can't be
//     reached.
//
// The format is Rive's runtime binary format, version 7 (see
// rive-runtime's runtime_header.hpp and the generated *_base.hpp files
// for the type and property keys used here).
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"sort"
)

func main() {
	if _, err := os.Stdout.Write(Build()); err != nil {
		fmt.Fprintln(os.Stderr, "rivgen:", err)
		os.Exit(1)
	}
}

// Rive type keys.
const (
	tBackboard         = 23
	tArtboard          = 1
	tNode              = 2
	tShape             = 3
	tRectangle         = 7
	tPointsPath        = 16
	tStraightVertex    = 5
	tFill              = 20
	tStroke            = 24
	tSolidColor        = 18
	tCubicEase         = 28
	tLinearAnimation   = 31
	tKeyedObject       = 25
	tKeyedProperty     = 26
	tKeyFrameDouble    = 30
	tKeyFrameColor     = 37
	tStateMachine      = 53
	tStateMachineBool  = 59
	tStateMachineLayer = 57
	tAnimationState    = 61
	tEntryState        = 63
	tAnyState          = 62
	tExitState         = 64
	tStateTransition   = 65
	tTransitionBool    = 71
)

// Rive property keys.
const (
	pName           = 4  // Component.name
	pParentID       = 5  // Component.parentId
	pWidth          = 7  // LayoutComponent.width (artboard)
	pHeight         = 8  // LayoutComponent.height (artboard)
	pArtboardX      = 9  // Node.xArtboard
	pArtboardY      = 10 // Node.yArtboard
	pOriginX        = 11 // Artboard.originX
	pOriginY        = 12 // Artboard.originY
	pX              = 13 // Node.x
	pY              = 14 // Node.y
	pScaleX         = 16 // TransformComponent.scaleX
	pScaleY         = 17 // TransformComponent.scaleY
	pOpacity        = 18 // WorldTransformComponent.opacity
	pPathWidth      = 20 // ParametricPath.width
	pPathHeight     = 21 // ParametricPath.height
	pVertexX        = 24 // Vertex.x
	pVertexY        = 25 // Vertex.y
	pRadiusTL       = 31 // Rectangle.cornerRadiusTL
	pIsClosed       = 32 // PointsCommonPath.isClosed
	pColor          = 37 // SolidColor.colorValue
	pThickness      = 47 // Stroke.thickness
	pObjectID       = 51 // KeyedObject.objectId
	pPropertyKey    = 53 // KeyedProperty.propertyKey
	pAnimName       = 55 // Animation.name
	pFPS            = 56 // LinearAnimation.fps
	pDuration       = 57 // LinearAnimation.duration
	pLoop           = 59 // LinearAnimation.loopValue
	pX1             = 63 // CubicInterpolator.x1
	pY1             = 64
	pX2             = 65
	pY2             = 66
	pFrame          = 67  // KeyFrame.frame
	pInterpType     = 68  // InterpolatingKeyFrame.interpolationType
	pInterpID       = 69  // InterpolatingKeyFrame.interpolatorId
	pValue          = 70  // KeyFrameDouble.value
	pColorValue     = 88  // KeyFrameColor.value
	pSMName         = 138 // StateMachineComponent.name
	pBoolValue      = 141 // StateMachineBool.value
	pAnimationID    = 149 // AnimationState.animationId
	pStateToID      = 151 // StateTransition.stateToId
	pDurationMs     = 158 // StateTransition.duration
	pInputID        = 155 // TransitionInputCondition.inputId
	pOpValue        = 156 // TransitionValueCondition.opValue
	pRadiusTR       = 161 // Rectangle.cornerRadiusTR
	pRadiusBL       = 162
	pRadiusBR       = 163
	pLinkRadius     = 164 // Rectangle.linkCornerRadius
	pTransitionFlag = 152 // StateTransition.flags
)

// Field types, as the runtime header's property table encodes them.
const (
	fUint   = 0 // also bools: one byte, 0 or 1
	fString = 1
	fDouble = 2
	fColor  = 3
)

var fieldType = map[int]int{
	pName: fString, pAnimName: fString, pSMName: fString,
	pColor: fColor, pColorValue: fColor,
	pParentID: fUint, pObjectID: fUint, pPropertyKey: fUint, pFPS: fUint,
	pDuration: fUint, pLoop: fUint, pFrame: fUint, pInterpType: fUint,
	pInterpID: fUint, pAnimationID: fUint, pStateToID: fUint,
	pDurationMs: fUint, pInputID: fUint, pOpValue: fUint, pTransitionFlag: fUint,
	pIsClosed: fUint, pBoolValue: fUint, pLinkRadius: fUint,
}

func typeOf(key int) int {
	if t, ok := fieldType[key]; ok {
		return t
	}
	return fDouble
}

type prop struct {
	key int
	val any // float64, int, string, uint32 (color) or bool
}

type object struct {
	typ   int
	props []prop
}

type writer struct {
	objs []object
	used map[int]bool
}

func (w *writer) add(typ int, props ...prop) {
	for _, p := range props {
		w.used[p.key] = true
	}
	w.objs = append(w.objs, object{typ, props})
}

func varuint(b *bytes.Buffer, v uint64) {
	var tmp [binary.MaxVarintLen64]byte
	b.Write(tmp[:binary.PutUvarint(tmp[:], v)])
}

func (w *writer) bytes() []byte {
	var b bytes.Buffer
	b.WriteString("RIVE")
	varuint(&b, 7) // major version
	varuint(&b, 0) // minor version
	varuint(&b, 0) // file id

	// Property table: every key used, with its field type, so a runtime
	// that doesn't know a key can still skip it.
	keys := make([]int, 0, len(w.used))
	for k := range w.used {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		varuint(&b, uint64(k))
	}
	varuint(&b, 0)
	var cur uint32
	bit := 0
	for i, k := range keys {
		cur |= uint32(typeOf(k)) << bit
		bit += 2
		// The runtime reads four 2-bit entries from each uint32.
		if bit == 8 || i == len(keys)-1 {
			_ = binary.Write(&b, binary.LittleEndian, cur)
			cur, bit = 0, 0
		}
	}

	for _, o := range w.objs {
		varuint(&b, uint64(o.typ))
		for _, p := range o.props {
			varuint(&b, uint64(p.key))
			switch v := p.val.(type) {
			case float64:
				_ = binary.Write(&b, binary.LittleEndian, math.Float32bits(float32(v)))
			case int:
				varuint(&b, uint64(v))
			case bool:
				if v {
					b.WriteByte(1)
				} else {
					b.WriteByte(0)
				}
			case uint32:
				_ = binary.Write(&b, binary.LittleEndian, v)
			case string:
				varuint(&b, uint64(len(v)))
				b.WriteString(v)
			default:
				panic(fmt.Sprintf("property %d: unsupported value %T", p.key, p.val))
			}
		}
		varuint(&b, 0)
	}
	return b.Bytes()
}

func p(key int, v any) prop { return prop{key, v} }

// Colors (ARGB).
const (
	blue  uint32 = 0xFF3F6FD8
	amber uint32 = 0xFFC9820F
	white uint32 = 0xFFFFFFFF
)

// Artboard component ids: indices in the artboard's object list, the
// artboard itself being 0. Earlier siblings draw on top, as in the Rive
// editor's hierarchy.
const (
	idBadge     = 1
	idHouse     = 2
	idTile      = 15
	idTileColor = 18
	idPing      = 19
	idPingColor = 22
	idEase      = 23
)

// Animation ids, in the order they are written.
const (
	animIdle = iota
	animHover
	animOK
	animWarn
)

// Build returns the .riv file.
func Build() []byte {
	w := &writer{used: map[int]bool{}}
	w.add(tBackboard)

	// 0: the artboard, 48×48 with the badge centred.
	w.add(tArtboard, p(pName, "Badge"), p(pWidth, 48.0), p(pHeight, 48.0),
		p(pArtboardX, 0.0), p(pArtboardY, 0.0), p(pOriginX, 0.0), p(pOriginY, 0.0))
	// 1: the badge group; hover lifts and grows it.
	w.add(tNode, p(pName, "badge"), p(pParentID, 0), p(pX, 24.0), p(pY, 24.0))
	// 2-14: the house, the same outline as outpost.svg (centred).
	w.add(tShape, p(pName, "house"), p(pParentID, idBadge))
	w.add(tPointsPath, p(pParentID, idHouse), p(pIsClosed, true))
	for _, v := range [][2]float64{{0, -10}, {10, -2}, {10, 10}, {3, 10}, {3, 3}, {-3, 3}, {-3, 10}, {-10, 10}, {-10, -2}} {
		w.add(tStraightVertex, p(pParentID, idHouse+1), p(pVertexX, v[0]), p(pVertexY, v[1]))
	}
	w.add(tFill, p(pParentID, idHouse))
	w.add(tSolidColor, p(pParentID, idHouse+11), p(pColor, white))
	// 15-18: the rounded blue tile, under the house.
	w.add(tShape, p(pName, "tile"), p(pParentID, idBadge))
	roundRect(w, idTile, 32, 8)
	w.add(tFill, p(pParentID, idTile))
	w.add(tSolidColor, p(pParentID, idTile+2), p(pColor, blue))
	// 19-22: the ping ring, outside the badge group so it doesn't lift.
	w.add(tShape, p(pName, "ping"), p(pParentID, 0), p(pX, 24.0), p(pY, 24.0), p(pOpacity, 0.0))
	roundRect(w, idPing, 32, 8)
	w.add(tStroke, p(pParentID, idPing), p(pThickness, 1.5))
	w.add(tSolidColor, p(pParentID, 21), p(pColor, blue))
	// 23: ease in-out.
	w.add(tCubicEase, p(pX1, 0.42), p(pY1, 0.0), p(pX2, 0.58), p(pY2, 1.0))

	// idle: a slow ping every four seconds.
	anim(w, "idle", 240, 1)
	ping(w, 0, 90)
	// hover: lifted, quicker pings.
	anim(w, "hover", 72, 1)
	keys(w, idBadge, pY, kf{0, 22.5})
	keys(w, idBadge, pScaleX, kf{0, 1.06})
	keys(w, idBadge, pScaleY, kf{0, 1.06})
	ping(w, 0, 60)
	// ok / warn: the tile and ping colour.
	anim(w, "ok", 1, 0)
	colorKey(w, idTileColor, blue)
	colorKey(w, idPingColor, blue)
	anim(w, "warn", 1, 0)
	colorKey(w, idTileColor, amber)
	colorKey(w, idPingColor, amber)

	// State machine "status": inputs hover (0) and warning (1).
	w.add(tStateMachine, p(pAnimName, "status"))
	w.add(tStateMachineBool, p(pSMName, "hover"), p(pBoolValue, false))
	w.add(tStateMachineBool, p(pSMName, "warning"), p(pBoolValue, false))
	toggleLayer(w, "motion", animIdle, animHover, 0, 200, 250)
	toggleLayer(w, "tone", animOK, animWarn, 1, 400, 400)
	return w.bytes()
}

func roundRect(w *writer, parent int, size, radius float64) {
	w.add(tRectangle, p(pParentID, parent), p(pPathWidth, size), p(pPathHeight, size),
		p(pLinkRadius, true), p(pRadiusTL, radius), p(pRadiusTR, radius), p(pRadiusBL, radius), p(pRadiusBR, radius))
}

func anim(w *writer, name string, frames, loop int) {
	w.add(tLinearAnimation, p(pAnimName, name), p(pFPS, 60), p(pDuration, frames), p(pLoop, loop))
}

type kf struct {
	frame int
	value float64
}

// keys keys a double property; frames ease in and out.
func keys(w *writer, id, key int, frames ...kf) {
	w.add(tKeyedObject, p(pObjectID, id))
	w.add(tKeyedProperty, p(pPropertyKey, key))
	for _, f := range frames {
		w.add(tKeyFrameDouble, p(pFrame, f.frame), p(pInterpType, 2), p(pInterpID, idEase), p(pValue, f.value))
	}
}

// ping grows the ring from the tile's edge and fades it out.
func ping(w *writer, start, end int) {
	w.add(tKeyedObject, p(pObjectID, idPing))
	for _, k := range []struct {
		key      int
		from, to float64
	}{{pScaleX, 1, 1.45}, {pScaleY, 1, 1.45}, {pOpacity, 0.6, 0}} {
		w.add(tKeyedProperty, p(pPropertyKey, k.key))
		w.add(tKeyFrameDouble, p(pFrame, start), p(pInterpType, 1), p(pValue, k.from))
		w.add(tKeyFrameDouble, p(pFrame, end), p(pInterpType, 1), p(pValue, k.to))
	}
}

func colorKey(w *writer, id int, c uint32) {
	w.add(tKeyedObject, p(pObjectID, id))
	w.add(tKeyedProperty, p(pPropertyKey, pColor))
	w.add(tKeyFrameColor, p(pFrame, 0), p(pInterpType, 1), p(pColorValue, c))
}

// toggleLayer writes a layer that plays off, switches to on while the
// bool input is true, and back when it's false. States: 0 entry, 1 any,
// 2 exit, 3 off, 4 on.
func toggleLayer(w *writer, name string, off, on, input, inMs, outMs int) {
	const (
		opEqual    = 0
		opNotEqual = 1
	)
	w.add(tStateMachineLayer, p(pSMName, name))
	w.add(tEntryState)
	w.add(tStateTransition, p(pStateToID, 3))
	w.add(tAnyState)
	w.add(tExitState)
	w.add(tAnimationState, p(pAnimationID, off))
	w.add(tStateTransition, p(pStateToID, 4), p(pDurationMs, inMs))
	w.add(tTransitionBool, p(pInputID, input), p(pOpValue, opEqual))
	w.add(tAnimationState, p(pAnimationID, on))
	w.add(tStateTransition, p(pStateToID, 3), p(pDurationMs, outMs))
	w.add(tTransitionBool, p(pInputID, input), p(pOpValue, opNotEqual))
}
