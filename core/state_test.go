package core

import (
	"encoding/json"
	"reflect"
	"testing"
	"unsafe"
)

// fill puts something into every field, so that a new one that nobody saves makes the test below fail.
func fill(v reflect.Value) {
	v = reflect.NewAt(v.Type(), unsafe.Pointer(v.UnsafeAddr())).Elem()
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			fill(v.Field(i))
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		for i := range 2 {
			fill(v.Index(i))
		}
	case reflect.String:
		v.SetString("<\x00 text")
	case reflect.Int, reflect.Int64:
		v.SetInt(2)
	case reflect.Uint8:
		v.SetUint('7')
	case reflect.Bool:
		v.SetBool(true)
	}
}

func TestStateHasAll(t *testing.T) {
	var c, back conversation
	fill(reflect.ValueOf(&c).Elem())
	for _, turns := range [][]turn{c.talk.turns, c.talk.old} {
		for _, turn := range turns {
			for _, m := range turn.messages {
				for i := range m.Calls { // of a call, a model has written only these
					m.Calls[i] = Call{ID: "1", Tool: "look", Args: json.RawMessage("{not JSON")}
				}
			}
		}
	}
	state, err := c.state()
	if err != nil {
		t.Fatal(err)
	}
	if err := back.restore(state); err != nil {
		t.Fatal(err)
	}
	c.id, c.saved, c.waited, c.offer, c.asked = "", state, false, nil, nil // these belong to the program that runs
	if !reflect.DeepEqual(c, back) {
		t.Errorf("saved\n%+v\nand got back\n%+v", c, back)
	}
}
