package server

import "github.com/buchin/cuan/internal/server/deploycoord"

type DeployJob = deploycoord.Job
type DeployCoordinator = deploycoord.Coordinator

func NewDeployCoordinator() *DeployCoordinator {
	return deploycoord.New()
}
