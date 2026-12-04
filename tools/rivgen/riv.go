package main

// A tiny writer for Rive's runtime binary format, version 7: just the
// objects Outpost Hub's animations use. The type and property keys come
// from rive-runtime's generated *_base.hpp files, the header layout from
// its runtime_header.hpp.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
)

// Rive type keys.
const (
	tBackboard         = 23
	tArtboard          = 1
	tNode              = 2
	tShape             = 3
	tEllipse           = 4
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
	pName           = 4   // Component.name
	pParentID       = 5   // Component.parentId
	pWidth          = 7   // LayoutComponent.width (artboard)
	pHeight         = 8   // LayoutComponent.height (artboard)
	pArtboardX      = 9   // Node.xArtboard
	pArtboardY      = 10  // Node.yArtboard
	pOriginX        = 11  // Artboard.originX
	pOriginY        = 12  // Artboard.originY
	pX              = 13  // Node.x
	pY              = 14  // Node.y
	pRotation       = 15  // TransformComponent.rotation (radians)
	pScaleX         = 16  // TransformComponent.scaleX
	pScaleY         = 17  // TransformComponent.scaleY
	pOpacity        = 18  // WorldTransformComponent.opacity
	pPathWidth      = 20  // ParametricPath.width
	pPathHeight     = 21  // ParametricPath.height
	pVertexX        = 24  // Vertex.x
	pVertexY        = 25  // Vertex.y
	pRadiusTL       = 31  // Rectangle.cornerRadiusTL
	pIsClosed       = 32  // PointsCommonPath.isClosed
	pColor          = 37  // SolidColor.colorValue
	pThickness      = 47  // Stroke.thickness
	pObjectID       = 51  // KeyedObject.objectId
	pPropertyKey    = 53  // KeyedProperty.propertyKey
	pAnimName       = 55  // Animation.name
	pFPS            = 56  // LinearAnimation.fps
	pDuration       = 57  // LinearAnimation.duration
	pLoop           = 59  // LinearAnimation.loopValue
	pX1             = 63  // CubicInterpolator.x1
	pY1             = 64  //
	pX2             = 65  //
	pY2             = 66  //
	pFrame          = 67  // KeyFrame.frame
	pInterpType     = 68  // InterpolatingKeyFrame.interpolationType
	pInterpID       = 69  // InterpolatingKeyFrame.interpolatorId
	pValue          = 70  // KeyFrameDouble.value
	pColorValue     = 88  // KeyFrameColor.value
	pSMName         = 138 // StateMachineComponent.name
	pBoolValue      = 141 // StateMachineBool.value
	pAnimationID    = 149 // AnimationState.animationId
	pStateToID      = 151 // StateTransition.stateToId
	pTransitionFlag = 152 // StateTransition.flags
	pInputID        = 155 // TransitionInputCondition.inputId
	pOpValue        = 156 // TransitionValueCondition.opValue
	pDurationMs     = 158 // StateTransition.duration
	pRadiusTR       = 161 // Rectangle.cornerRadiusTR
	pRadiusBL       = 162 //
	pRadiusBR       = 163 //
	pLinkRadius     = 164 // Rectangle.linkCornerRadius
	pClip           = 196 // LayoutComponent.clip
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
	pIsClosed: fUint, pBoolValue: fUint, pLinkRadius: fUint, pClip: fUint,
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

func p(key int, v any) prop { return prop{key, v} }

type object struct {
	typ   int
	props []prop
}

// file collects the objects of one .riv file, in order.
type file struct {
	objs []object
	used map[int]bool
	// next is the id the next artboard component gets: ids are indices in
	// the artboard's object list, the artboard itself being 0.
	next int
}

func newFile() *file {
	f := &file{used: map[int]bool{}}
	f.add(tBackboard)
	return f
}

// add writes an object that isn't an artboard component (animations,
// keys, state machine parts).
func (f *file) add(typ int, props ...prop) {
	for _, pr := range props {
		f.used[pr.key] = true
	}
	f.objs = append(f.objs, object{typ, props})
}

// comp writes an artboard component and returns its id.
func (f *file) comp(typ int, props ...prop) int {
	f.add(typ, props...)
	id := f.next
	f.next++
	return id
}

// artboard starts the (single) artboard, w×h.
func (f *file) artboard(name string, w, h float64, clip bool) {
	f.next = 0
	f.comp(tArtboard, p(pName, name), p(pWidth, w), p(pHeight, h),
		p(pArtboardX, 0.0), p(pArtboardY, 0.0), p(pOriginX, 0.0), p(pOriginY, 0.0), p(pClip, clip))
}

// Colors are ARGB.

// node adds a group at x, y under parent.
func (f *file) node(name string, parent int, x, y float64) int {
	return f.comp(tNode, p(pName, name), p(pParentID, parent), p(pX, x), p(pY, y))
}

// shape adds a filled ellipse or rounded rectangle centred at x, y.
// Earlier siblings draw on top, as in the Rive editor's hierarchy.
func (f *file) shape(name string, parent int, x, y float64, path int, w, h, radius float64, color uint32) (shape, fillColor int) {
	shape = f.comp(tShape, p(pName, name), p(pParentID, parent), p(pX, x), p(pY, y))
	f.path(shape, path, w, h, radius)
	fill := f.comp(tFill, p(pParentID, shape))
	fillColor = f.comp(tSolidColor, p(pParentID, fill), p(pColor, color))
	return shape, fillColor
}

func (f *file) path(shape, path int, w, h, radius float64) {
	if path == tEllipse {
		f.comp(tEllipse, p(pParentID, shape), p(pPathWidth, w), p(pPathHeight, h))
		return
	}
	f.comp(tRectangle, p(pParentID, shape), p(pPathWidth, w), p(pPathHeight, h),
		p(pLinkRadius, true), p(pRadiusTL, radius), p(pRadiusTR, radius), p(pRadiusBL, radius), p(pRadiusBR, radius))
}

// polygon adds a filled closed straight-edged shape.
func (f *file) polygon(name string, parent int, color uint32, pts ...[2]float64) int {
	shape := f.comp(tShape, p(pName, name), p(pParentID, parent))
	pp := f.comp(tPointsPath, p(pParentID, shape), p(pIsClosed, true))
	for _, v := range pts {
		f.comp(tStraightVertex, p(pParentID, pp), p(pVertexX, v[0]), p(pVertexY, v[1]))
	}
	fill := f.comp(tFill, p(pParentID, shape))
	return f.comp(tSolidColor, p(pParentID, fill), p(pColor, color))
}

// ease adds an ease-in-out interpolator and returns its id.
func (f *file) ease() int {
	return f.comp(tCubicEase, p(pX1, 0.42), p(pY1, 0.0), p(pX2, 0.58), p(pY2, 1.0))
}

// anim starts a linear animation at 60 fps; loop is 0 one-shot, 1 loop.
func (f *file) anim(name string, frames, loop int) {
	f.add(tLinearAnimation, p(pAnimName, name), p(pFPS, 60), p(pDuration, frames), p(pLoop, loop))
}

type kf struct {
	frame int
	value float64
}

// keyed keys double properties of one object; with an interpolator id
// the frames ease, with -1 they're linear.
type keyed struct {
	key    int
	frames []kf
}

func (f *file) keys(id, ease int, props ...keyed) {
	f.add(tKeyedObject, p(pObjectID, id))
	for _, k := range props {
		f.add(tKeyedProperty, p(pPropertyKey, k.key))
		for _, fr := range k.frames {
			if ease >= 0 {
				f.add(tKeyFrameDouble, p(pFrame, fr.frame), p(pInterpType, 2), p(pInterpID, ease), p(pValue, fr.value))
			} else {
				f.add(tKeyFrameDouble, p(pFrame, fr.frame), p(pInterpType, 1), p(pValue, fr.value))
			}
		}
	}
}

func (f *file) colorKey(id int, c uint32) {
	f.add(tKeyedObject, p(pObjectID, id))
	f.add(tKeyedProperty, p(pPropertyKey, pColor))
	f.add(tKeyFrameColor, p(pFrame, 0), p(pInterpType, 1), p(pColorValue, c))
}

// stateMachine starts a state machine with the given bool inputs (ids in
// order).
func (f *file) stateMachine(name string, inputs ...string) {
	f.add(tStateMachine, p(pAnimName, name))
	for _, in := range inputs {
		f.add(tStateMachineBool, p(pSMName, in), p(pBoolValue, false))
	}
}

// toggleLayer writes a layer that plays animation off, switches to on
// while the bool input is true, and back when it's false, mixing over
// inMs and outMs. States: 0 entry, 1 any, 2 exit, 3 off, 4 on.
func (f *file) toggleLayer(name string, off, on, input, inMs, outMs int) {
	const (
		opEqual    = 0
		opNotEqual = 1
	)
	f.add(tStateMachineLayer, p(pSMName, name))
	f.add(tEntryState)
	f.add(tStateTransition, p(pStateToID, 3))
	f.add(tAnyState)
	f.add(tExitState)
	f.add(tAnimationState, p(pAnimationID, off))
	f.add(tStateTransition, p(pStateToID, 4), p(pDurationMs, inMs))
	f.add(tTransitionBool, p(pInputID, input), p(pOpValue, opEqual))
	f.add(tAnimationState, p(pAnimationID, on))
	f.add(tStateTransition, p(pStateToID, 3), p(pDurationMs, outMs))
	f.add(tTransitionBool, p(pInputID, input), p(pOpValue, opNotEqual))
}

func varuint(b *bytes.Buffer, v uint64) {
	var tmp [binary.MaxVarintLen64]byte
	b.Write(tmp[:binary.PutUvarint(tmp[:], v)])
}

// bytes encodes the file.
func (f *file) bytes() []byte {
	var b bytes.Buffer
	b.WriteString("RIVE")
	varuint(&b, 7) // major version
	varuint(&b, 0) // minor version
	varuint(&b, 0) // file id

	// Property table: every key used, with its field type, so a runtime
	// that doesn't know a key can still skip it.
	keys := make([]int, 0, len(f.used))
	for k := range f.used {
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

	for _, o := range f.objs {
		varuint(&b, uint64(o.typ))
		for _, pr := range o.props {
			varuint(&b, uint64(pr.key))
			switch v := pr.val.(type) {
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
				panic(fmt.Sprintf("property %d: unsupported value %T", pr.key, pr.val))
			}
		}
		varuint(&b, 0)
	}
	return b.Bytes()
}
