package cubes

import (
	"slices"
	"testing"
)

func TestRegistry(t *testing.T) {
	t.Setenv("BORG_CONFIG_DIR", t.TempDir())
	r, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Resolve(""); err == nil {
		t.Fatal("Resolve in an empty registry succeeded")
	}
	if err := r.Add("work", "/cubes/work"); err != nil {
		t.Fatal(err)
	}
	if err := r.Add("private", "/cubes/private"); err != nil {
		t.Fatal(err)
	}
	if err := r.Add("work", "/elsewhere"); err == nil {
		t.Error("a cube was registered twice")
	}
	if err := r.Add("Not Valid", "/x"); err == nil {
		t.Error("an invalid name was accepted")
	}
	if err := r.Save(); err != nil {
		t.Fatal(err)
	}

	r, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if name, c, err := r.Resolve(""); err != nil || name != "work" || c.Home != "/cubes/work" {
		t.Errorf("default = %s, %+v, %v", name, c, err)
	}
	if name, c, err := r.Resolve("private"); err != nil || name != "private" || c.Home != "/cubes/private" {
		t.Errorf("private = %s, %+v, %v", name, c, err)
	}
	if _, _, err := r.Resolve("nope"); err == nil {
		t.Error("Resolve of an unknown cube succeeded")
	}
	if !slices.Equal(r.Names(), []string{"private", "work"}) {
		t.Errorf("Names() = %v", r.Names())
	}
}
