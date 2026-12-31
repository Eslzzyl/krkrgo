package tjs

import (
	"errors"
	"reflect"
	"slices"
)

func appendGCTraceHost(hosts []Host, candidate Host) []Host {
	if candidate == nil {
		return hosts
	}
	candidateType := reflect.TypeOf(candidate)
	if candidateType.Comparable() {
		for _, host := range hosts {
			if reflect.TypeOf(host) == candidateType && host == candidate {
				return hosts
			}
		}
	}
	return append(hosts, candidate)
}

const vmGCAllocationThreshold = 8192
const vmGCMaxAllocationThreshold = 8 * vmGCAllocationThreshold

func (v *VM) gcDue() bool {
	return v.allocationsSinceGC >= max(vmGCAllocationThreshold, v.gcLiveAllocationTarget)
}

type gcMarks struct {
	base   ObjectID
	bits   []uint64
	sparse map[ObjectID]struct{}
}

func (m *gcMarks) reset(objects int) {
	// Most recently allocated IDs are close together. Bound the dense window
	// independently of the global ID counter; older or interleaved IDs use the map.
	words := min(max(vmGCAllocationThreshold/64, (objects+15)/16), 1<<14)
	m.bits = slices.Grow(m.bits[:0], words)[:words]
	clear(m.bits)
	clear(m.sparse)
	end := ObjectID(nextObjectID.Load())
	m.base = end - min(end, ObjectID(words*64-1))
}

func (m *gcMarks) contains(id ObjectID) bool {
	offset := id - m.base
	if word := offset / 64; word < ObjectID(len(m.bits)) {
		return m.bits[word]&(uint64(1)<<(offset%64)) != 0
	}
	_, ok := m.sparse[id]
	return ok
}

func markObjectID(id ObjectID, seen *gcMarks, pending *[]ObjectID) {
	if id == 0 {
		return
	}
	offset := id - seen.base
	if word := offset / 64; word < ObjectID(len(seen.bits)) {
		mask := uint64(1) << (offset % 64)
		if seen.bits[word]&mask != 0 {
			return
		}
		seen.bits[word] |= mask
	} else {
		if _, ok := seen.sparse[id]; ok {
			return
		}
		if seen.sparse == nil {
			seen.sparse = make(map[ObjectID]struct{})
		}
		seen.sparse[id] = struct{}{}
	}
	*pending = append(*pending, id)
}
func markValue(value Value, seen *gcMarks, pending *[]ObjectID) {
	if value.Kind() != KindObject {
		return
	}
	ref := value.ObjectRef()
	markObjectID(ref.Object, seen, pending)
	if ref.Context != ref.Object {
		markObjectID(ref.Context, seen, pending)
	}
}
func (v *VM) markObject(id ObjectID, seen *gcMarks, pending *[]ObjectID) {
	o, ok := v.Objects.Lookup(id)
	if !ok {
		return
	}
	// Tracing needs the same live values as Entries, without sorted UTF-16 keys.
	o.mu.RLock()
	if o.valid {
		for _, m := range o.members {
			if m.valid {
				markValue(m.value, seen, pending)
			}
		}
	}
	o.mu.RUnlock()
	if m := v.meta[id]; m != nil {
		markObjectID(m.classObject, seen, pending)
		markObjectID(m.nativeConstructor, seen, pending)
		markObjectID(m.owner, seen, pending)
		markObjectID(m.superContext, seen, pending)
		markObjectID(m.lexicalContext, seen, pending)
		markObjectID(m.superOwner, seen, pending)
		markObjectID(m.scriptFinalizer, seen, pending)
		for _, base := range m.classBases {
			markObjectID(base, seen, pending)
		}
		for _, base := range m.superclassBases {
			markObjectID(base, seen, pending)
		}
		for _, x := range m.array {
			markValue(x, seen, pending)
		}
		for _, x := range m.arrayMethods {
			markValue(x, seen, pending)
		}
		for _, x := range m.stringMethods {
			markValue(x, seen, pending)
		}
		if m.methodContextSet {
			markValue(m.methodContext, seen, pending)
		}
		if m.legacyProperty != nil {
			markValue(m.legacyProperty.getter, seen, pending)
			markValue(m.legacyProperty.setter, seen, pending)
		}
		if m.variantProperty != nil {
			markValue(*m.variantProperty, seen, pending)
		}
		for _, scope := range m.capturedScopes {
			for _, x := range scope {
				markValue(x, seen, pending)
			}
		}
		for _, x := range m.capturedWiths {
			markValue(x, seen, pending)
		}
	}
}
func (v *VM) Root(value Value) error {
	if _, err := v.handle(value); err != nil {
		return err
	}
	v.roots[value.ObjectRef()] = struct{}{}
	return nil
}
func (v *VM) AddRoot(value Value) error { return v.Root(value) }
func (v *VM) Unroot(value Value) {
	if value.Kind() == KindObject {
		delete(v.roots, value.ObjectRef())
	}
}
func (v *VM) RemoveRoot(value Value) { v.Unroot(value) }

// CollectGarbage traces VM globals, explicit roots, host roots and native
// outgoing references, then removes unmarked objects from the identity table.
// Explicit collection is only allowed while no interpreter frame is active.
func (v *VM) CollectGarbage(host Host) (int, error) {
	if v == nil || v.Objects == nil {
		return 0, nil
	}
	if v.depth != 0 || len(v.frameRoots) != 0 {
		return 0, errors.New("TJS collection requires an idle interpreter")
	}
	return v.collectGarbage(host)
}
func (v *VM) collectAtSafePoint(host Host) (int, error) {
	if v == nil || v.Objects == nil {
		return 0, nil
	}
	if v.depth == 0 || len(v.frameRoots) != v.depth {
		return 0, errors.New("TJS collection safe point has incomplete interpreter roots")
	}
	return v.collectGarbage(host)
}
func (v *VM) collectGarbage(host Host) (int, error) {
	if v.collecting {
		return 0, errors.New("TJS collection is already in progress")
	}
	v.collecting = true
	defer func() { v.collecting = false }()
	seen := &v.gcSeen
	seen.reset(len(v.meta))
	pending := append(v.gcPending[:0], 0)
	for _, x := range v.Globals {
		markValue(x, seen, &pending)
	}
	for ref := range v.roots {
		markValue(ObjectValue(ref), seen, &pending)
	}
	for _, x := range v.literals {
		markValue(x, seen, &pending)
	}
	for _, value := range v.transientRoots {
		markValue(value, seen, &pending)
	}
	for _, frameRoots := range v.frameRoots {
		for _, value := range frameRoots.instructionRoots {
			markValue(value, seen, &pending)
		}
		for _, value := range frameRoots.registers {
			markValue(value, seen, &pending)
		}
		frame := frameRoots.frame
		if frame == nil {
			continue
		}
		markObjectID(frame.context, seen, &pending)
		markObjectID(frame.owner, seen, &pending)
		for _, scope := range frame.scopes {
			for _, value := range scope {
				markValue(value, seen, &pending)
			}
		}
		for _, value := range frame.withs {
			markValue(value, seen, &pending)
		}
		for _, value := range frame.args {
			markValue(value, seen, &pending)
		}
		if frame.pending != nil {
			markValue(frame.pending.value, seen, &pending)
		}
	}
	for _, frameRoots := range v.legacyRoots {
		for _, value := range frameRoots.registers {
			markValue(value, seen, &pending)
		}
		markValue(frameRoots.context, seen, &pending)
	}
	hosts := v.gcHosts[:0]
	hosts = appendGCTraceHost(hosts, host)
	for _, frameRoots := range v.frameRoots {
		hosts = appendGCTraceHost(hosts, frameRoots.host)
	}
	for _, host := range hosts {
		if r, ok := host.(HostRoots); ok {
			for _, x := range r.GCRoots() {
				markValue(x, seen, &pending)
			}
		}
	}
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		v.markObject(id, seen, &pending)
		for _, host := range hosts {
			if tr, ok := host.(HostTraceObjects); ok {
				for _, x := range tr.GCTrace(id) {
					markValue(x, seen, &pending)
				}
			}
		}
	}
	removedIDs := v.gcRemoved[:0]
	kept := v.idOrder[:0]
	for _, id := range v.idOrder {
		if id == 0 || seen.contains(id) {
			kept = append(kept, id)
			continue
		}
		v.Objects.Remove(id)
		delete(v.meta, id)
		delete(v.roots, ObjectRef{Object: id})
		removedIDs = append(removedIDs, id)
	}
	v.idOrder = kept
	registry.dropIDs(v.Objects, removedIDs)
	v.gcPending = pending
	v.gcHosts = hosts
	v.gcRemoved = removedIDs
	v.allocationsSinceGC = 0
	for i := range v.frameRoots {
		frame := &v.frameRoots[i]
		frame.instructionRootsAtGC = len(frame.instructionRoots)
	}
	// Larger live graphs take longer to trace. Amortize that cost over new
	// allocations while keeping the amount of uncollected garbage bounded.
	v.gcLiveAllocationTarget = min(uint64(len(v.meta))/2, vmGCMaxAllocationThreshold)
	return len(removedIDs), nil
}

// Release drops VM-owned script state and dispatch registry entries. It is the
// explicit lifetime boundary for a VM whose host is shutting down.
func (v *VM) Release() error {
	if v == nil {
		return nil
	}
	if v.depth != 0 || len(v.frameRoots) != 0 {
		return errors.New("TJS release requires an idle interpreter")
	}
	registry.dropScope(v.Objects)
	v.Objects = nil
	v.Globals = nil
	v.roots = nil
	v.frameRoots = nil
	v.legacyRoots = nil
	v.transientRoots = nil
	v.meta = nil
	v.literals = nil
	v.constructing = nil
	v.idOrder = nil
	clear(v.frameScratch[:])
	v.inlineEvalPrograms = nil
	v.gcSeen = gcMarks{}
	v.gcPending = nil
	v.gcHosts = nil
	v.gcRemoved = nil
	return nil
}
func (v *VM) GC(host Host) error             { _, e := v.CollectGarbage(host); return e }
func (v *VM) Collect(host Host) (int, error) { return v.CollectGarbage(host) }
