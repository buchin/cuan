package server

import (
	"github.com/buchin/cuan/internal/server/taskoutput"
	"github.com/buchin/cuan/internal/task"
)

var taskOutputANSI = taskoutput.OutputANSI

type taskOutputRecorder = taskoutput.Recorder

func newTaskOutputRecorder(s *task.Service, id string) *taskOutputRecorder {
	return taskoutput.NewRecorder(s, id)
}
