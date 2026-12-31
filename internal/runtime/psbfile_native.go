package runtime

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/eslzzyl/krkrgo/internal/assets"
	"github.com/eslzzyl/krkrgo/internal/tjs"
)

func installPSBFileNative(vm *tjs.VM) error {
	if vm == nil {
		return fmt.Errorf("psbfile.dll requires a VM")
	}
	if _, installed := vm.Globals["PSBFile"]; installed {
		return nil
	}
	class, err := vm.RegisterNativeClass("PSBFile")
	if err != nil {
		return err
	}
	for _, method := range []string{"@initialize", "@invalidate", "PSBFile", "finalize", "load"} {
		if err := vm.RegisterNativeMethod(class, method, "PSBFile."+method); err != nil {
			return err
		}
	}
	return vm.RegisterNativeProperty(class, "root", "PSBFile.get:root", "")
}

func (s *Services) psbFileNative(vm *tjs.VM, context tjs.Value, operation string, args []tjs.Value) (tjs.Value, error) {
	switch operation {
	case "@initialize", "@invalidate", "finalize":
		return tjs.VoidValue, nil
	case "PSBFile", "load":
		if len(args) == 0 {
			if operation == "PSBFile" {
				return tjs.VoidValue, nil
			}
			return tjs.VoidValue, fmt.Errorf("PSBFile.load: missing argument 0")
		}
		root, err := s.loadPSBRoot(vm, args[0])
		if err != nil {
			return tjs.IntegerValue(0), nil
		}
		if err := tjs.SetMember(vm.Objects, context, "_psbRoot", root); err != nil {
			return tjs.VoidValue, err
		}
		return tjs.IntegerValue(1), nil
	case "get:root":
		if !tjs.HasMember(vm.Objects, context, "_psbRoot") {
			return vm.NewDictionary()
		}
		return tjs.GetMember(vm.Objects, context, "_psbRoot")
	default:
		return tjs.VoidValue, fmt.Errorf("unsupported PSBFile operation %q", operation)
	}
}

func (s *Services) loadPSBRoot(vm *tjs.VM, source tjs.Value) (tjs.Value, error) {
	var data []byte
	if source.Kind() == tjs.KindOctet {
		data = source.Octets()
	} else {
		if source.Kind() != tjs.KindString {
			return tjs.VoidValue, fmt.Errorf("PSBFile source must be a storage string or Octet")
		}
		var err error
		data, err = s.readStorage(source.Text())
		if err != nil {
			return tjs.VoidValue, err
		}
	}
	doc, err := assets.ParsePSB(data)
	if err != nil {
		return tjs.VoidValue, err
	}
	if source.Kind() == tjs.KindString && s != nil && s.Storage != nil {
		if err := s.Storage.RegisterPSBMediaResources(source.Text(), psbResourceData(doc.Root, data)); err != nil {
			return tjs.VoidValue, err
		}
	}
	return psbValueToTJS(vm, doc.Root, data, 0)
}

func psbResourceData(root assets.Value, data []byte) map[string][]byte {
	resources := make(map[string][]byte)
	var visit func(assets.Value, []string)
	visit = func(value assets.Value, path []string) {
		switch item := value.(type) {
		case assets.Resource:
			if len(path) != 0 && item.Offset >= 0 && item.Length >= 0 &&
				item.Offset <= len(data) && item.Length <= len(data)-item.Offset {
				resources[strings.Join(path, "/")] = data[item.Offset : item.Offset+item.Length]
			}
		case []assets.Value:
			for index, child := range item {
				switch child.(type) {
				case assets.Resource, []assets.Value, map[string]assets.Value:
					visit(child, append(path, strconv.Itoa(index)))
				}
			}
		case map[string]assets.Value:
			var keys []string
			for key, child := range item {
				switch child.(type) {
				case assets.Resource, []assets.Value, map[string]assets.Value:
					keys = append(keys, key)
				}
			}
			sort.Strings(keys)
			for _, key := range keys {
				visit(item[key], append(path, key))
			}
		}
	}
	visit(root, nil)
	return resources
}

func psbValueToTJS(vm *tjs.VM, value assets.Value, data []byte, depth int) (tjs.Value, error) {
	if depth > 128 {
		return tjs.VoidValue, fmt.Errorf("PSB value nesting exceeds limit")
	}
	switch v := value.(type) {
	case nil:
		return tjs.VoidValue, nil
	case bool:
		if v {
			return tjs.IntegerValue(1), nil
		}
		return tjs.IntegerValue(0), nil
	case int64:
		return tjs.IntegerValue(v), nil
	case float64:
		return tjs.RealValue(v), nil
	case string:
		return tjs.StringValue(v), nil
	case []assets.Value:
		items := make([]tjs.Value, len(v))
		for i, item := range v {
			converted, err := psbValueToTJS(vm, item, data, depth+1)
			if err != nil {
				return tjs.VoidValue, err
			}
			items[i] = converted
		}
		return vm.NewArray(items)
	case map[string]assets.Value:
		object, err := vm.NewDictionary()
		if err != nil {
			return tjs.VoidValue, err
		}
		// Fresh dictionaries have no inherited properties or existing setters.
		dictionary, _ := vm.Objects.Lookup(object.ObjectRef().Object)
		for name, item := range v {
			converted, err := psbValueToTJS(vm, item, data, depth+1)
			if err != nil {
				return tjs.VoidValue, err
			}
			if err := dictionary.SetString(name, converted); err != nil {
				return tjs.VoidValue, err
			}
		}
		return object, nil
	case assets.Resource:
		if v.Offset < 0 || v.Length < 0 || v.Offset > len(data) || v.Length > len(data)-v.Offset {
			return tjs.VoidValue, fmt.Errorf("PSB resource range outside file")
		}
		return tjs.OctetValue(data[v.Offset : v.Offset+v.Length]), nil
	default:
		return tjs.VoidValue, fmt.Errorf("unsupported PSB value type %T", value)
	}
}
