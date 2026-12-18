package model

import octsepiida "github.com/SchemaBio/Octopus/pkg/sepiida"

type (
	SepiidaStatus            = octsepiida.Status
	SepiidaWorkflow          = octsepiida.Workflow
	SepiidaTask              = octsepiida.Task
	SepiidaAgentSession      = octsepiida.AgentSession
	SepiidaWorkflowResponse  = octsepiida.WorkflowResponse
	SepiidaWorkflowsResponse = octsepiida.WorkflowsResponse
	SepiidaTasksResponse     = octsepiida.TasksResponse
	SepiidaArchiveMetadata   = octsepiida.ArchiveMetadata
)

const (
	SepiidaStatusUnknown   = octsepiida.StatusUnknown
	SepiidaStatusReady     = octsepiida.StatusReady
	SepiidaStatusRunning   = octsepiida.StatusRunning
	SepiidaStatusSuccess   = octsepiida.StatusSuccess
	SepiidaStatusFailed    = octsepiida.StatusFailed
	SepiidaStatusCancelled = octsepiida.StatusCancelled
)
