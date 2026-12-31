package work

// Event kinds written to the event_log by the work service. They share the
// work.<verb> namespace so subscribers can filter on the prefix.
const (
	// EventWorkCreated is emitted when a work item is inserted.
	EventWorkCreated = "work.created"
	// EventWorkUpdated is emitted for a field-only update.
	EventWorkUpdated = "work.updated"
	// EventWorkClaimed is emitted when an exclusive claim binds a new owner.
	EventWorkClaimed = "work.claimed"
	// EventWorkLeaseRenewed is emitted when the holding owner re-claims and
	// extends its lease.
	EventWorkLeaseRenewed = "work.lease_renewed"
	// EventWorkReleased is emitted when a claim is handed back to the pool.
	EventWorkReleased = "work.released"
	// EventWorkStatusChanged is emitted for every other lifecycle transition.
	EventWorkStatusChanged = "work.status_changed"
	// EventWorkDependencyAdded is emitted when a dependency edge is added.
	EventWorkDependencyAdded = "work.dependency_added"
	// EventWorkDependencyRemoved is emitted when a dependency edge is removed.
	EventWorkDependencyRemoved = "work.dependency_removed"
	// EventWorkBaseRefreshed is emitted when base_commit moves to the upstream
	// merge-base.
	EventWorkBaseRefreshed = "work.base_refreshed"
	// EventWorkVerifyCompleted is emitted after a verification run is recorded.
	EventWorkVerifyCompleted = "work.verify_completed"
	// EventWorkLoopBreakerTripped is emitted when repeated identical failures,
	// or the verify attempt ceiling, block the work item automatically.
	EventWorkLoopBreakerTripped = "work.loop_breaker_tripped"
	// EventWorkReviewRecorded is emitted for each reviewer verdict.
	EventWorkReviewRecorded = "work.review_recorded"
	// EventWorkReviewEscalated is emitted when consecutive rejections require a
	// human decision.
	EventWorkReviewEscalated = "work.review_escalated"
	// EventWorkCompleted is emitted when a work item is closed out.
	EventWorkCompleted = "work.completed"
	// EventWorkCompletionReported is emitted when a dispatched run posts its
	// structured completion report for a work item.
	EventWorkCompletionReported = "work.completion_reported"
)
