package service

import (
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
)

// Every column of a service and its build config is copied into a level, or is
// named here as staying behind: one that is forgotten makes the copy build or
// run differently.
func TestACopyLeavesNothingBehindByAccident(t *testing.T) {
	src := db.Service{}
	fill(reflect.ValueOf(&src).Elem())
	check(t, serviceCopy(src, uuid.New()), []string{
		"Base", "StackID", "NodeID", "DeployedAt", "LatestDeployFailed", "LastLogs", "LastLogsAt", "DismissedHints", "DeployedSpecHash",
	}, copiedServiceFields, []string{"ProjectID", "Name", "Type", "Slug", "Image", "Status", "LineageID"})

	build := db.BuildConfig{}
	fill(reflect.ValueOf(&build).Elem())
	check(t, buildConfigCopy(build, uuid.New()), []string{
		"Base", "LastBuiltImage", "LastBuiltAt", "ImagesKept", "RepoURL", "DeployToken", "DeployHookHost", "DeployHookCalledAt",
	}, copiedBuildFields, []string{"ServiceID", "Branch", "AutoDeploy"})
}

// check wants each field of copied set, or in left; and each one set either
// followed by a preview's copy, or in own.
func check(t *testing.T, copied any, left, followed, own []string) {
	t.Helper()
	v := reflect.ValueOf(copied)
	for i := range v.NumField() {
		f := v.Type().Field(i)
		if relation(f.Type) {
			continue
		}
		if set := !v.Field(i).IsZero(); set == slices.Contains(left, f.Name) {
			t.Errorf("%s.%s: copied %v", v.Type().Name(), f.Name, set)
		} else if set && slices.Contains(followed, f.Name) == slices.Contains(own, f.Name) {
			t.Errorf("%s.%s: does a preview's copy follow it?", v.Type().Name(), f.Name)
		}
	}
}

func relation(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return false
	}
	_, model := t.FieldByName("Base")
	return model
}

func fill(v reflect.Value) {
	for i := range v.NumField() {
		f := v.Field(i)
		if relation(f.Type()) {
			continue
		}
		switch f.Kind() {
		case reflect.String:
			f.SetString("x")
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int, reflect.Int32, reflect.Int64:
			f.SetInt(7)
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		case reflect.Map:
			f.Set(reflect.MakeMap(f.Type()))
		case reflect.Array:
			f.Index(0).SetUint(1)
		}
	}
}
