package server

import (
	"github.com/buchin/cuan/internal/server/inboxreview"
	"github.com/buchin/cuan/internal/task"
)

type inboxReportedEvidence = inboxreview.ReportedEvidence

const inboxReportProvenancePolicy = inboxreview.ReportProvenancePolicy

func inboxReportEvidence(d *task.TaskDetailResponse) inboxReportedEvidence {
	return inboxreview.ReportEvidence(d)
}

func inboxReviewNeedsProvenanceRepair(d *task.TaskDetailResponse) bool {
	return inboxreview.ReviewNeedsProvenanceRepair(d)
}
