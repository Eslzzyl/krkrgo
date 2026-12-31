# TJS and KAG Porting Status

## Reference and scope

The Rust tree is a migration/API reference; official C++ [`krkrz`](https://github.com/krkrz/krkrz) is the semantic and acceptance target. TJS implementation is in `internal/tjs`; KAG tokenization is in `internal/kag`, with execution/native integration in `internal/runtime`.

## TJS implementation

[`compiler.go`](../internal/tjs/compiler.go) provides scanning, parsing, preprocessing, and compilation through `Compile`, `CompileExpression`, and `CompileEval`; eval-operator scripts accept either expressions or statements. [`vm.go`](../internal/tjs/vm.go) implements `VM`, execution, object/class and native dispatch, and budget-aware execution. Related source includes [`object.go`](../internal/tjs/object.go), [`dispatch.go`](../internal/tjs/dispatch.go), [`gc.go`](../internal/tjs/gc.go), and [`preprocessor.go`](../internal/tjs/preprocessor.go).

The implemented TJS subset includes functions, closures, rest/spread/forward arguments, exception handling, `with`, loop/switch control flow, octet literals, native/class dispatch, conditional preprocessing, bounded arrays, program validation, and serialization. `NaN` and `Infinity` compile as numeric literals. In a call, `...` forwards all arguments received by the current function, while `*` forwards only its unnamed-rest arguments; array spread remains available as `array*`. `with` member bindings participate in name lookup for declarations and assignments as well as reads; a declaration initializer updates a matching active `with` member before introducing a local, while an uninitialized declaration neither writes nor masks an existing member. It does not represent full TJS2 compatibility.
VM host array helpers `NewArray`, `AppendArray`, and `ClearArray` keep array elements and length visible through both VM dispatch and the legacy object-table dispatcher.

`Dictionary.assign`, `assignStruct`, and `clear` are static methods. Dictionary instances expose a `clear` member only when it is explicitly present, including through legacy dispatch and after loading `saveStruct`; this lets KAG handlers distinguish a missing `clear` tag attribute from a supplied one. The plugin's `saveStruct2` and `toStructString` additions are also static on `Dictionary`, while its `Array` methods remain available on instances.

When a function runs with an `incontextof` receiver, assignments to declared script globals update the existing global member, so subsequent unqualified reads see the assigned value rather than a stale `void` member.

TJS arrays support in-place `sort(orderOrComparator, stable)`: `+`/omitted, `-`, `0`, `9`, `a`, and `z` select normal, reverse, numeric, reverse-numeric, string, and reverse-string order; an object comparator receives `(left, right)` and returns a truthy value when the left item precedes the right. The optional second argument enables stable sorting, and `sort` returns `void`.

Top-level named function and property declarations are available from the start of their script, including when referenced by earlier statements; their original declaration statements remain in place so declaration-time replacement behavior remains intact. Declarations nested in blocks or `with` contexts are not hoisted.

Variables declared in a `for` initializer are local to that loop, including its condition and step expression. A same-named outer variable becomes visible again after the loop.

Script class declarations compile to the existing `Class`, `Function`, and `Property` descriptors. The VM supports empty classes, multiple evaluated base expressions, base-to-derived instance initialization, class-named constructors, inherited method/property lookup, `super` method/property dispatch, native-class initialization through the class dispatch path, rebinding cached native base-constructor calls to the instance under construction, and default parameter expressions in functions and class methods. Top-level class declarations register their class objects with the script before its statements execute, so earlier statements can refer to later declarations. Base expressions and class-context initialization remain deferred until class lookup or construction; resolved bases initialize once against the instance, in base-to-derived order.

An `&object.member` property reference binds before `incontextof`, so `*(&object.member incontextof receiver)` dereferences the descriptor on `receiver`; assigning through the reference invokes its setter on that same object. Unbound references retain the execution context used by the dereference. The right operand of `incontextof` supplies its object as the new `this` receiver, even when that operand already carries a bound context.

Legacy `SETP` writes through VM-owned property descriptors using the bound receiver. `invalidate` runs a script instance's finalizer before clearing its valid state.
Legacy reads through the `this` proxy search the context object, including inherited members, before falling back to the global object. Only a missing-member result triggers that fallback; a present member whose value is `void` still shadows a global of the same name, matching the C++ intercode executor.


The Go scanner joins adjacent string literals that use the same quote delimiter, including across whitespace and newlines. Comments and differing delimiters keep literals separate; commas in arrays and call arguments and the ordinary `+` operator remain parser-level syntax.

The TJS preprocessor supports `@if`, `@elif`, `@else`, and `@endif` conditional directives in source before compilation. These are TJS preprocessor directives, not KAG scenario tags.

TJS String values expose `sprintf` using the C++ `TJSFormatString` subset: integer (`diouxX`), real (`fegEG`), and string (`cs`) conversions, flags, fixed or `*` width/precision, and escaped percent signs. `escape` provides the C-style escaping used by script-generated expressions. `split` treats its first argument as a set of UTF-16 delimiter characters and its third, optional argument purges empty fields. String member lookup exposes supported methods only; an unknown property such as `storage` is not manufactured into a method. Formatting and string precision follow UTF-16 code-unit semantics.
TJS `Math` is provided by the runtime native with constants and the implemented standard numeric operations. The package-level xorshift `random` generator and its seeding behavior are described in [Runtime and native services](runtime-natives.md).



### Runtime preprocessor environment

The official C++ runtime initializes the TJS preprocessor symbol `kirikiriz` to `1`, and the Rust runtime follows the same convention. Go runtime sessions now initialize the same symbol and reuse one preprocessor across `Session.ExecuteStorage` and `Scripts` storage execution, preserving definitions across source units.

### Known TJS gaps

- Session storage execution supports source TJS and the implemented compiled `TJS2` intercode subset, including `TYPEOF` (in-place conversion to the TJS type name), class-object constants, class-body initialization, deferred superclass getters, member methods, and VM construction. The legacy dispatcher covers every opcode in `tjsInterCodeGen.h`'s `tTJSVMCodes`, including `CCL` (`ContinuousClear`: a start register plus a raw element count cleared to void, with the comparison flag untouched). A `CCL` operand that cannot be executed safely, such as a negative count or a range past the allocated register frame, returns an explicit error naming the opcode and the reference behavior instead of approximating it.
- Registered `Scripts.compileStorage` and `Scripts.dump` operations return unsupported errors: bytecode output and heap dumping are unavailable. Object-valued `Scripts.setCallMissing(object)` is implemented and enables the missing-member protocol for that object.
- `Scripts.textEncoding` applies to `Scripts` storage execution; `Session.ExecuteStorage` retains its separate automatic-decoding behavior.
- Class member modifiers such as `static`, `private`, and `protected` remain unsupported by the compiler.

## KAG implementation

[`internal/kag/parser.go`](../internal/kag/parser.go) parses source into ordered tokens/tags and restorable cursors. Runtime [`KAGParser`](../internal/runtime/kag_parser.go) exposes parser state; [`kag_execution.go`](../internal/runtime/kag_execution.go) adds bounded `Step`/`Run` execution and callbacks. The documented subset includes conditions, jump/call/return/end, ignore blocks, macros/parameter macros, `emb`, inline scripts, callbacks, budgets, and state restoration. Physical-line `[iscript]`/`[endscript]` blocks and their `@iscript`/`@endscript` forms preserve source and start-line metadata, run only on active branches through the Session VM's `onScript` callback, and report unterminated blocks at their source location. `KAGParserEx` shares the same implementation.
The native-compatible surface also exposes `clear`, `assign`, and `popMacroArgs`, plus read-only `mp`/`macroParams` snapshots for the active macro frame. A macro-body `*` attribute copies the active frame's arguments into the called tag before explicit attributes override them, and KAG conditional/entity expressions evaluate with both aliases bound to that frame. Assignment copies parser state into the existing target object and keeps the target's VM-bound callbacks. Conductor checkpoints copy each queue that exists on the script object; legacy conductors with only `pendings` remain saveable and restorable.

Line-command tags written as `@tag` are recognized after leading spaces or tabs, as in the tab-indented `@clip`/`@wait` commands in Amairo animation scenarios. Indentation on lines containing only bracket tags is treated as command formatting; indented ordinary text remains text.

A tag-level `cond` attribute is evaluated in the script context before dispatch, removed from the attribute list, and drops the tag when it evaluates false, matching the reference parser. `if`, `elsif`, `else`, `endif`, `ignore`, and `endignore` still reach the conditional state machine so block nesting stays correct.

A lone `*` line is ignored rather than indexed as an empty first label; named labels such as `*first` are still indexed normally.

An empty label passed to `Jump`/`goToLabel` is a no-op, matching C++ KAG behavior. This permits storage-only transitions to load a scenario without attempting to resolve an empty label.

`KAGParser.callLabel` keeps its return frame independently of the active scenario cursor, so callers may load another storage and jump to its target before returning to the original storage.
Local label calls suspend active macro expansion frames until the called label returns, then resume the caller's macro at the next token. Nested local and cross-storage calls preserve those suspended frames through `store`, `restore`, and parser assignment.

Macro definition ranges are indexed token-wise, but definitions become visible only when execution reaches them: `macro` registers at its closing `endmacro`, and `pmacro` registers when its tag is reached. Repeated definitions replace earlier entries, matching the reference `TJS_MEMBERENSURE` behavior. This preserves earlier uses of an existing macro while preventing use before a later definition; definitions in inactive conditional branches are not registered. Nested definitions follow the same execution-order rule and skip their bodies. Definitions remain registered across `loadScenario`, `clear`, `store`, and `restore`. Macro argument frames stack in expansion order, so `%name|fallback` substitution sees the innermost frame.

The native `macros` and `paramMacros` properties expose read-only projections of the live definitions. `macros` maps each name to canonical KAG text rendered from the tokenized body; the reference `[macropop]` sentinel is omitted because this executor pops macro frames structurally, and raw quoting or original `@tag` spelling is not retained by the tokenizer. `paramMacros` maps each parameter macro name to the flat `[name, value, ...]` array documented for KAGParserEx, with a leading `&` on entity-valued entries. Both projections return one stable dictionary per parser instance, refresh from the live definitions on every read, and drop entries removed by `erasemacro`/`erasepmacro`. The `macros` property itself is read-only, matching the reference `TJS_DENY_NATIVE_PROP_SETTER`; member writes to a projection dictionary are not consulted by the executor and are discarded on the next read.

### Compatibility exercised by the lovelyday replay

The compatibility changes exercised this round cover KAG macro argument handling, structural line breaks and comments, and the pointer-to-script interaction chain. Macro argument frames expose the arguments expected by parameter macros and are popped on completion; structural newlines and comments are kept distinct from visible scenario text and tags. The replayed interaction proceeds from pointer hit testing through the layer event callback into KAG/TJS handlers. This is tested behavior for the exercised paths, not blanket support for all KAG macros, tags, or input semantics.

### Known KAG gaps

- Read-only `curLineStr` reports the last physical source line read, starting with the first line on load; labels and jumps leave it unchanged until the next line is read. Parsed scenarios carry optional source lines, checkpoints persist the current-line index, and new cross-scenario frames serialize their source lines. Legacy checkpoints remain loadable, but old local checkpoints omitted the current-line index, so it is inferred best-effort from the cursor; old cross-scenario frames omitted source lines and cannot recover exact physical text.
- `macros` projection values are canonical renderings of tokenized bodies rather than the reference's recorded source text, so exact quoting, `[macropop]`, and `@tag` spelling cannot be round-tripped. Projection dictionaries are read-only views: member writes are not used as macro definitions.
- Broader C++ KAG tag behavior remains unimplemented; parser support does not imply full runtime tag execution.

## C++ comparison

The acceptance comparison is C++ TJS/KAG behavior, not just matching Rust API spellings. Unsupported bytecode and scenario operations return explicit errors instead of silent approximations.

**C++ reference:** [Kirikiri Z source](https://github.com/krkrz/krkrz). The workspace migration reference is `/Users/eslzzyl/WorkSpace/Rust/krkrz_rs`.
