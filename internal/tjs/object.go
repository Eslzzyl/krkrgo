package tjs

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"unicode/utf16"
)

// ObjectCategory identifies the engine-side dispatch object implementation.
type ObjectCategory uint8

const (
	CategoryGlobal ObjectCategory = iota
	CategoryNamespace
	CategoryDictionary
	CategoryArray
	CategoryFunction
	CategoryClass
	CategoryInstance
	CategoryProperty
	CategoryNative
	CategoryMethod
)

var nextObjectID atomic.Uint64

// Function, Property, and Class are descriptors used by the compiler/runtime
// boundary. Program is intentionally opaque here: the VM/compiler owns its
// concrete representation and this package only preserves the descriptor.
type Function struct {
	Name       string
	Parameters []string
	Rest       string
	Members    []Function
	Properties []Property
	Program    Program
}

type Property struct {
	Name   string
	Getter *Function
	Setter *Function
}

type Class struct {
	Name        string
	Aliases     []string
	Bases       []Program
	Methods     []Function
	Properties  []Property
	Initializer Program
}

func (f Function) Clone() Function {
	clone := Function{Name: f.Name, Parameters: append([]string(nil), f.Parameters...), Rest: f.Rest, Program: f.Program}
	clone.Members = make([]Function, len(f.Members))
	for i := range f.Members {
		clone.Members[i] = f.Members[i].Clone()
	}
	clone.Properties = make([]Property, len(f.Properties))
	for i := range f.Properties {
		clone.Properties[i] = f.Properties[i].Clone()
	}
	return clone
}
func (p Property) Clone() Property {
	var g, s *Function
	if p.Getter != nil {
		x := p.Getter.Clone()
		g = &x
	}
	if p.Setter != nil {
		x := p.Setter.Clone()
		s = &x
	}
	return Property{Name: p.Name, Getter: g, Setter: s}
}
func (c Class) Clone() Class {
	r := Class{Name: c.Name, Aliases: append([]string(nil), c.Aliases...), Initializer: c.Initializer}
	r.Bases = append([]Program(nil), c.Bases...)
	r.Methods = make([]Function, len(c.Methods))
	for i := range c.Methods {
		r.Methods[i] = c.Methods[i].Clone()
	}
	r.Properties = make([]Property, len(c.Properties))
	for i := range c.Properties {
		r.Properties[i] = c.Properties[i].Clone()
	}
	return r
}

// PropertyEntry is an enumerated object member. Key retains the TJS UTF-16
// name, while Name is convenient for ordinary Unicode member names.
type PropertyEntry struct {
	Key   UTF16
	Name  string
	Value Value
	Flags uint32
	Valid bool
}

type member struct {
	value Value
	flags uint32
	valid bool
}

// Object is a stable-identity property container. Its address is never used as
// script identity; ID remains stable even if Go moves references to the object.
type Object struct {
	mu          sync.RWMutex
	ID          ObjectID
	Category    ObjectCategory
	members     map[string]member
	arrayLength int64
	valid       bool
}

func NewObject(categories ...ObjectCategory) *Object {
	category := CategoryDictionary
	if len(categories) != 0 {
		category = categories[0]
	}
	id := ObjectID(nextObjectID.Add(1))
	return &Object{ID: id, Category: category, valid: true}
}
func (o *Object) Ref(context ...ObjectID) ObjectRef {
	if o == nil {
		return ObjectRef{}
	}
	return NewObjectRef(o.ID, context...)
}
func (o *Object) IsValid() bool { return o != nil && o.validRead() }
func (o *Object) validRead() bool {
	if o == nil {
		return false
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.valid
}
func (o *Object) Invalidate() {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.valid = false
	o.mu.Unlock()
}

var errInvalidObject = errors.New("TJS object is invalid")

func (o *Object) checkValid() error {
	if o == nil || !o.validRead() {
		return errInvalidObject
	}
	return nil
}

func memberKey(units UTF16) string {
	b := make([]byte, len(units)*2)
	for i, unit := range units {
		b[2*i] = byte(unit)
		b[2*i+1] = byte(unit >> 8)
	}
	return string(b)
}

func memberKeyString(name string) string {
	var key [64]byte
	return string(appendMemberKeyString(key[:0], name))
}

// appendMemberKeyString encodes the same UTF-16 units as UTF16FromString.
// Lookups can use a stack buffer because the key is never stored in the map.
func appendMemberKeyString(key []byte, name string) []byte {
	key = slices.Grow(key, len(name)*2)
	for _, r := range name {
		if r <= 0xffff {
			key = binary.LittleEndian.AppendUint16(key, uint16(r))
		} else {
			high, low := utf16.EncodeRune(r)
			key = binary.LittleEndian.AppendUint16(key, uint16(high))
			key = binary.LittleEndian.AppendUint16(key, uint16(low))
		}
	}
	return key
}

func (o *Object) Set(name string, value Value) error { return o.SetString(name, value) }

// SetString sets a member addressed by a Go string name without first
// materializing UTF-16 units on an existing-member update.
func (o *Object) SetString(name string, value Value) error {
	if o == nil {
		return errInvalidObject
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return errInvalidObject
	}
	if o.Category == CategoryArray {
		if index, indexed := canonicalArrayIndex(name); indexed {
			if index >= int64(maxVMArrayLength) {
				return fmt.Errorf("TJS array length limit exceeded")
			}
			if index >= o.arrayLength {
				o.arrayLength = index + 1
			}
		}
	}
	k := memberKeyString(name)
	if o.members == nil {
		o.members = make(map[string]member)
	}
	m, ok := o.members[k]
	if !ok {
		m = member{valid: true}
	}
	m.value = value
	m.valid = true
	o.members[k] = m
	return nil
}

func (o *Object) SetUnits(key UTF16, value Value) error {
	if o == nil {
		return errInvalidObject
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return errInvalidObject
	}
	if o.Category == CategoryArray {
		if index, indexed := canonicalArrayIndex(key.String()); indexed {
			if index >= int64(maxVMArrayLength) {
				return fmt.Errorf("TJS array length limit exceeded")
			}
			if index >= o.arrayLength {
				o.arrayLength = index + 1
			}
		}
	}
	k := memberKey(key)
	if o.members == nil {
		o.members = make(map[string]member)
	}
	m, ok := o.members[k]
	if !ok {
		m = member{valid: true}
	}
	m.value = value
	m.valid = true
	o.members[k] = m
	return nil
}
func (o *Object) SetFlags(name string, flags uint32) error {
	if o == nil {
		return errInvalidObject
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return errInvalidObject
	}
	k := memberKey(UTF16FromString(name))
	if o.members == nil {
		o.members = make(map[string]member)
	}
	m, ok := o.members[k]
	if !ok {
		m = member{valid: true}
	}
	m.flags = flags
	m.valid = true
	o.members[k] = m
	return nil
}

// ChangeFlags updates the requested flag bits on an existing member. Missing
// members are ignored; callers that need a member create it first.
func (o *Object) ChangeFlags(name string, set, clear uint32) error {
	if o == nil {
		return errInvalidObject
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return errInvalidObject
	}
	o.changeFlagsLocked(memberKeyString(name), set, clear)
	return nil
}

// ChangeFlagsUnits is ChangeFlags for a member addressed by its UTF-16 units,
// which preserves unpaired surrogates in script-created names.
func (o *Object) ChangeFlagsUnits(key UTF16, set, clear uint32) error {
	if o == nil {
		return errInvalidObject
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return errInvalidObject
	}
	o.changeFlagsLocked(memberKey(key), set, clear)
	return nil
}

func (o *Object) changeFlagsLocked(k string, set, clear uint32) {
	m, ok := o.members[k]
	if !ok {
		return
	}
	m.flags = m.flags&^clear | set
	o.members[k] = m
}

func (o *Object) Get(name string) (Value, bool) { return o.GetString(name) }
func (o *Object) GetString(name string) (Value, bool) {
	m, ok := o.getStringMember(name)
	return m.value, ok
}

func (o *Object) getStringMember(name string) (member, bool) {
	if o == nil {
		return member{}, false
	}
	var scratch [64]byte
	key := appendMemberKeyString(scratch[:0], name)
	o.mu.RLock()
	defer o.mu.RUnlock()
	if !o.valid {
		return member{}, false
	}
	m, ok := o.members[string(key)]
	if !ok || !m.valid {
		return member{}, false
	}
	return m, true
}
func (o *Object) GetUnits(key UTF16) (Value, bool) {
	if o == nil {
		return Value{}, false
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	if !o.valid {
		return Value{}, false
	}
	m, ok := o.members[memberKey(key)]
	if !ok || !m.valid {
		return Value{}, false
	}
	return m.value, true
}
func (o *Object) Delete(name string) bool { return o.DeleteString(name) }
func (o *Object) DeleteString(name string) bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return false
	}
	k := memberKeyString(name)
	if _, ok := o.members[k]; !ok {
		return false
	}
	delete(o.members, k)
	return true
}
func (o *Object) DeleteUnits(key UTF16) bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return false
	}
	k := memberKey(key)
	if _, ok := o.members[k]; !ok {
		return false
	}
	delete(o.members, k)
	return true
}
func (o *Object) InvalidateMember(name string) bool {
	return o.InvalidateMemberUnits(UTF16FromString(name))
}
func (o *Object) InvalidateMemberUnits(key UTF16) bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.valid {
		return false
	}
	k := memberKey(key)
	m, ok := o.members[k]
	if !ok {
		return false
	}
	m.valid = false
	o.members[k] = m
	return true
}
func (o *Object) IsMemberValid(name string) bool {
	if o == nil {
		return false
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	m, ok := o.members[memberKeyString(name)]
	return o.valid && ok && m.valid
}

// Entries returns members in UTF-16 lexicographic order, matching Rust's
// BTreeMap and the engine's deterministic enumeration behaviour.
// memberKeyUTF16 reverses memberKey without losing unpaired surrogate units.
func memberKeyUTF16(key string) UTF16 {
	if len(key)%2 != 0 {
		return nil
	}
	units := make(UTF16, len(key)/2)
	for i := range units {
		units[i] = uint16(key[2*i]) | uint16(key[2*i+1])<<8
	}
	return units
}

func (o *Object) Entries() []PropertyEntry {
	if o == nil {
		return nil
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	if !o.valid {
		return nil
	}
	type keyedMember struct {
		key    UTF16
		member member
	}
	all := make([]keyedMember, 0, len(o.members))
	for key, m := range o.members {
		if m.valid {
			all = append(all, keyedMember{key: memberKeyUTF16(key), member: m})
		}
	}
	sort.Slice(all, func(i, j int) bool { return compareUTF16(all[i].key, all[j].key) < 0 })
	out := make([]PropertyEntry, len(all))
	for i, entry := range all {
		out[i] = PropertyEntry{
			Key:   entry.key,
			Name:  entry.key.String(),
			Value: entry.member.value,
			Flags: entry.member.flags,
			Valid: entry.member.valid,
		}
	}
	return out
}
func (o *Object) Enumerate() []UTF16 {
	entries := o.Entries()
	out := make([]UTF16, len(entries))
	for i, e := range entries {
		out[i] = e.Key
	}
	return out
}
func (o *Object) Keys() []string {
	entries := o.Entries()
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}
func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	if !o.valid {
		return 0
	}
	n := 0
	for _, m := range o.members {
		if m.valid {
			n++
		}
	}
	return n
}

type legacyClassBodyKey struct {
	bytecode *DecodedBytecode
	object   int
}

// ObjectTable is an explicit identity table used by an engine/VM. It does not
// infer identity from pointers and keeps invalidated objects addressable until
// the owner deliberately removes them.
type ObjectTable struct {
	mu                    sync.RWMutex
	objects               map[ObjectID]*Object
	classInstanceNames    map[ObjectID][]string
	registeredClassInfo   map[ObjectID]bool
	instanceClasses       map[ObjectID]ObjectID
	legacyClassBodySource map[legacyClassBodyKey]ObjectID
}

func NewObjectTable() *ObjectTable {

	return &ObjectTable{
		objects:               make(map[ObjectID]*Object),
		classInstanceNames:    make(map[ObjectID][]string),
		registeredClassInfo:   make(map[ObjectID]bool),
		instanceClasses:       make(map[ObjectID]ObjectID),
		legacyClassBodySource: make(map[legacyClassBodyKey]ObjectID),
	}
}
func (t *ObjectTable) RegisterClassInstance(instanceID, classID ObjectID) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.instanceClasses[instanceID] = classID
	t.mu.Unlock()
}

func (t *ObjectTable) ClassForInstance(instanceID ObjectID) (ObjectID, bool) {
	if t == nil {
		return 0, false
	}
	t.mu.RLock()
	classID, ok := t.instanceClasses[instanceID]
	t.mu.RUnlock()
	return classID, ok
}

// RegisterLegacyClassBodySource associates one decoded class-body object with
// its class context so REGMEMBER uses that class's members on the active instance.

func (t *ObjectTable) RegisterLegacyClassBodySource(bytecode *DecodedBytecode, object int, classID ObjectID) {
	if t == nil || bytecode == nil || classID == 0 {
		return
	}
	t.mu.Lock()
	t.legacyClassBodySource[legacyClassBodyKey{bytecode: bytecode, object: object}] = classID
	t.mu.Unlock()
}

// LegacyClassBodySource returns the registered class context for one body.

func (t *ObjectTable) LegacyClassBodySource(bytecode *DecodedBytecode, object int) (ObjectID, bool) {
	if t == nil || bytecode == nil {
		return 0, false
	}
	t.mu.RLock()
	classID, ok := t.legacyClassBodySource[legacyClassBodyKey{bytecode: bytecode, object: object}]
	t.mu.RUnlock()
	return classID, ok
}
func (t *ObjectTable) New(categories ...ObjectCategory) *Object {
	o := NewObject(categories...)
	t.mu.Lock()
	t.objects[o.ID] = o
	t.mu.Unlock()
	return o
}
func (t *ObjectTable) Add(o *Object) error {
	if t == nil || o == nil {
		return errInvalidObject
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.objects[o.ID]; ok {
		return errors.New("duplicate TJS object ID")
	}
	t.objects[o.ID] = o
	return nil
}
func (t *ObjectTable) Lookup(id ObjectID) (*Object, bool) {
	if t == nil {
		return nil, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	o, ok := t.objects[id]
	return o, ok
}
func (t *ObjectTable) AddClassInstanceMember(objectID ObjectID, name string) error {
	if t == nil {
		return errInvalidObject
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.objects[objectID]; !ok {
		return errors.New("TJS class instance metadata target is unavailable")
	}
	t.classInstanceNames[objectID] = append(t.classInstanceNames[objectID], name)
	return nil
}

func (t *ObjectTable) RegisterClassInstanceMembers(objectID ObjectID) error {
	if t == nil {
		return errInvalidObject
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.objects[objectID]; !ok {
		return errors.New("TJS class instance metadata target is unavailable")
	}
	t.registeredClassInfo[objectID] = true
	return nil
}

// BindObjectMemberClosures applies the object-this binding performed by the
// legacy VM's RegisterObjectMember callback to the members currently stored on
// the destination object. Class bodies may add more members after REGMEMBER,
// so this operation only visits the destination's current entries.
func (t *ObjectTable) BindObjectMemberClosures(objectID ObjectID) error {
	if t == nil {
		return errInvalidObject
	}
	object, ok := t.Lookup(objectID)
	if !ok {
		return errInvalidObject
	}
	for _, entry := range object.Entries() {
		if !entry.Valid || entry.Flags&StaticMember != 0 || entry.Value.Kind() != KindObject || entry.Value.IsNull() {
			continue
		}
		if err := object.SetUnits(entry.Key, ObjectValue(NewObjectRef(entry.Value.ObjectRef().Object, objectID))); err != nil {
			return err
		}
	}
	return nil
}

func (t *ObjectTable) CopyClassInstanceMembers(classID, instanceID ObjectID) error {
	return t.copyClassInstanceMembers(classID, instanceID, false)
}

// CopyClassInstanceMembersWithSyntheticName excludes the descriptor's
// generated readonly `name` metadata while copying script class members.
func (t *ObjectTable) CopyClassInstanceMembersWithSyntheticName(classID, instanceID ObjectID) error {
	return t.copyClassInstanceMembers(classID, instanceID, true)
}

func (t *ObjectTable) copyClassInstanceMembers(classID, instanceID ObjectID, syntheticName bool) error {
	if t == nil {
		return errInvalidObject
	}
	t.mu.RLock()
	classObject := t.objects[classID]
	instance := t.objects[instanceID]
	names, registered := t.classInstanceNames[classID]
	if registered {
		names = append([]string(nil), names...)
	}
	t.mu.RUnlock()
	if classObject == nil || instance == nil || classID == instanceID {
		return errInvalidObject
	}
	if registered {
		for _, name := range names {
			value, found := classObject.Get(name)
			if !found {
				continue
			}
			if err := instance.Set(name, bindClassInstanceMember(value, instanceID)); err != nil {
				return err
			}
			if _, flags, direct := hasDirect(classObject, UTF16FromString(name)); direct {
				if err := instance.SetFlags(name, flags&^(HiddenMember|StaticMember)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, entry := range classObject.Entries() {
		if !entry.Valid || entry.Flags&StaticMember != 0 {
			continue
		}
		if syntheticName && entry.Name == "name" && entry.Flags&MemberReadOnly != 0 {
			continue
		}
		if err := instance.Set(entry.Name, bindClassInstanceMember(entry.Value, instanceID)); err != nil {
			return err
		}
		if err := instance.SetFlags(entry.Name, entry.Flags); err != nil {
			return err
		}
	}
	return nil
}

func bindClassInstanceMember(value Value, instanceID ObjectID) Value {
	if value.Kind() == KindObject && !value.IsNull() {
		return ObjectValue(NewObjectRef(value.ObjectRef().Object, instanceID))
	}
	return value
}

func (t *ObjectTable) ClassInstanceMembers(classID ObjectID) ([]string, bool) {
	if t == nil {
		return nil, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if !t.registeredClassInfo[classID] {
		return nil, false
	}
	return append([]string(nil), t.classInstanceNames[classID]...), true
}
func (t *ObjectTable) Remove(id ObjectID) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.objects[id]; !ok {
		return false
	}
	delete(t.objects, id)
	delete(t.classInstanceNames, id)
	delete(t.registeredClassInfo, id)
	delete(t.instanceClasses, id)
	for key, classID := range t.legacyClassBodySource {
		if classID == id {
			delete(t.legacyClassBodySource, key)
		}
	}
	return true
}
func (t *ObjectTable) Ref(id ObjectID, context ...ObjectID) (ObjectRef, bool) {
	o, ok := t.Lookup(id)
	if !ok || !o.IsValid() {
		return ObjectRef{}, false
	}
	return o.Ref(context...), true
}
