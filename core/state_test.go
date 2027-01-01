package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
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

// The weekday of every date stands there, and the time can't be taken for the other half of the day.
func TestCalendar(t *testing.T) {
	at := time.Date(2027, 1, 31, 10, 29, 0, 0, time.UTC) // a month after this day has no such day
	got := calendar(at)
	for _, want := range []string{"January 2027: 1 Fri, 2 Sat,", " 14 Thu,", " 31 Sun.\nFebruary 2027: 1 Mon,", " 28 Sun."} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing in\n%s", want, got)
		}
	}
	if strings.Contains(got, "March") || calendar(at) != calendar(at.AddDate(0, 0, -30)) {
		t.Errorf("it has to be the same for the whole month:\n%s", got)
	}
	for hour, want := range map[int]string{0: "at night", 4: "at night", 10: "in the morning", 12: "in the afternoon", 22: "in the evening", 23: "at night"} {
		if got := moment(at.Add(time.Duration(hour-10) * time.Hour)); !strings.HasSuffix(got, want) {
			t.Errorf("at %d it says %q", hour, got)
		}
	}
}
