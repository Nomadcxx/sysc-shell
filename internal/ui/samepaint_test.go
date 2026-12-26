package ui

import (
	"reflect"
	"testing"
)

// SamePaint names every field by hand, so a new Node field that it does
// not compare would leave stale pixels on the bar. This changes each field in
// turn and expects the comparison to notice.
func TestSamePaintComparesEveryField(t *testing.T) {
	if !SamePaint(&Node{}, &Node{}) {
		t.Fatal("two empty nodes differ")
	}
	typ := reflect.TypeOf(Node{})
	for i := range typ.NumField() {
		if typ.Field(i).Name == "Children" {
			continue // Callers walk children themselves.
		}
		changeEachLeaf(t, typ.Field(i).Name, []int{i}, typ.Field(i).Type)
	}
}

func changeEachLeaf(t *testing.T, name string, index []int, typ reflect.Type) {
	t.Helper()
	if typ.Kind() == reflect.Struct {
		for i := range typ.NumField() {
			changeEachLeaf(t, name+"."+typ.Field(i).Name, append(append([]int(nil), index...), i), typ.Field(i).Type)
		}
		return
	}
	var changed Node
	v := reflect.ValueOf(&changed).Elem().FieldByIndex(index)
	if !v.CanSet() {
		t.Errorf("%s is unexported: check by hand that it is compared", name)
		return
	}
	setNonZero(t, name, v)
	if SamePaint(&Node{}, &changed) || SamePaint(&changed, &Node{}) {
		t.Errorf("a change to %s goes unnoticed", name)
	}
	if v.Kind() == reflect.Func {
		return // Two callbacks cannot be compared, so they always count as changed.
	}
	copied := changed
	if !SamePaint(&changed, &copied) {
		t.Errorf("equal nodes with %s set count as changed", name)
	}
	// Same length, different content.
	if v.Kind() == reflect.Slice {
		other := changed
		slice := reflect.MakeSlice(v.Type(), 1, 1)
		reflect.ValueOf(&other).Elem().FieldByIndex(index).Set(slice)
		if SamePaint(&changed, &other) {
			t.Errorf("a change inside %s goes unnoticed", name)
		}
	}
}

func setNonZero(t *testing.T, name string, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.String:
		v.SetString("x")
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
	case reflect.Func:
		v.Set(reflect.MakeFunc(v.Type(), func([]reflect.Value) []reflect.Value { return nil }))
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		setNonZero(t, name, v.Index(0))
	case reflect.Array:
		setNonZero(t, name, v.Index(v.Len()-1))
	case reflect.Struct:
		setNonZero(t, name, v.Field(0))
	default:
		t.Fatalf("%s: add kind %s to this test", name, v.Kind())
	}
}
