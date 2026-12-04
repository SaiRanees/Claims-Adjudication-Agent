package main

import (
	"fmt"
	"testing"
)

func TestDevHalfArgs(t *testing.T) {
	const runDevHalf = "-timeout 4h -v -run ^(TestTheDevHalfThroughTheWorkflow)$ ./internal/api"
	tests := []struct {
		name    string
		args    []string
		env     string
		goArgs  string
		wantErr bool
	}{
		{name: "both modes by default", env: "map[TEST_DEV_HALF:both]", goArgs: "[" + runDevHalf + "]"},
		{name: "one mode", args: []string{"single"}, env: "map[TEST_DEV_HALF:single]", goArgs: "[" + runDevHalf + "]"},
		{name: "the loop", args: []string{"loop"}, env: "map[TEST_DEV_HALF:loop]", goArgs: "[" + runDevHalf + "]"},
		{
			name: "an export runs both modes and the step-limit test", args: []string{"-export"},
			env:    "map[TEST_DEV_HALF:both TEST_EXPORT_HISTORIES:1]",
			goArgs: "[-timeout 4h -v -run ^(TestTheDevHalfThroughTheWorkflow|TestALoopAtItsTurnLimitRoutesWithStepLimit)$ ./internal/api]",
		},
		{name: "an export of one mode is refused", args: []string{"loop", "-export"}, wantErr: true},
		{name: "an unknown argument", args: []string{"all"}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, goArgs, err := devHalfArgs(tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err %v, want an error: %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if fmt.Sprint(env) != tt.env || fmt.Sprint(goArgs) != tt.goArgs {
				t.Errorf("env %v, args %v;\nwant %s, %s", env, goArgs, tt.env, tt.goArgs)
			}
		})
	}
}
