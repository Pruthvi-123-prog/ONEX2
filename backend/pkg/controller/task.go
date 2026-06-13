package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"pentagi/pkg/database"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/providers"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
)

type FlowUpdater interface {
	SetStatus(ctx context.Context, status database.FlowStatus) error
	ShouldAutoFinishOnTaskCompletion(ctx context.Context) bool
	Finish(ctx context.Context) error
}

type TaskWorker interface {
	GetTaskID() int64
	GetFlowID() int64
	GetUserID() int64
	GetTitle() string
	IsCompleted() bool
	IsWaiting() bool
	GetStatus(ctx context.Context) (database.TaskStatus, error)
	SetStatus(ctx context.Context, status database.TaskStatus) error
	GetResult(ctx context.Context) (string, error)
	SetResult(ctx context.Context, result string) error
	PutInput(ctx context.Context, input string) error
	Run(ctx context.Context) error
	Finish(ctx context.Context) error
}

type taskWorker struct {
	mx        *sync.RWMutex
	stc       SubtaskController
	taskCtx   *TaskContext
	updater   FlowUpdater
	completed bool
	waiting   bool
}

const (
	planningStartedMessage   = "Preparing execution plan"
	planningCompletedMessage = "Execution plan prepared"
	defaultSubtaskBatchSize  = 4
	sequentialSubtaskBatch   = 1
)

func NewTaskWorker(
	ctx context.Context,
	flowCtx *FlowContext,
	input string,
	updater FlowUpdater,
) (TaskWorker, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "controller.NewTaskWorker")
	defer span.End()

	ctx = tools.PutAgentContext(ctx, database.MsgchainTypePrimaryAgent)

	titleCtx, cancelTitle := withPlanningTimeout(ctx, planningTimeoutSeconds(flowCtx, defaultTaskTitleTimeoutSeconds))
	defer cancelTitle()

	title, err := flowCtx.Provider.GetTaskTitle(titleCtx, input)
	if err != nil {
		handlePreTaskPlanningFailure(ctx, flowCtx, updater, err)
		return nil, fmt.Errorf("failed to get task title: %w", err)
	}

	task, err := flowCtx.DB.CreateTask(ctx, database.CreateTaskParams{
		Status: database.TaskStatusCreated,
		Title:  title,
		Input:  input,
		FlowID: flowCtx.FlowID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create task in DB: %w", err)
	}

	flowCtx.Publisher.TaskCreated(ctx, task, []database.Subtask{})

	taskCtx := &TaskContext{
		FlowContext: *flowCtx,
		TaskID:      task.ID,
		TaskTitle:   title,
		TaskInput:   input,
	}
	stc := NewSubtaskController(taskCtx)
	tw := &taskWorker{
		mx:        &sync.RWMutex{},
		stc:       stc,
		taskCtx:   taskCtx,
		updater:   updater,
		completed: false,
		waiting:   false,
	}

	_, err = taskCtx.MsgLog.PutTaskMsg(
		ctx,
		database.MsglogTypeInput,
		taskCtx.TaskID,
		"", // thinking is empty because this is input
		input,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to put input for task %d: %w", taskCtx.TaskID, err)
	}

	if err := tw.SetStatus(ctx, database.TaskStatusRunning); err != nil {
		return nil, fmt.Errorf("failed to mark task %d running before planning: %w", taskCtx.TaskID, err)
	}
	tw.bootstrapLiveBrowser(ctx)
	tw.logPlanningEvent(ctx, database.MsglogTypeThoughts, planningStartedMessage)

	generateCtx, cancelGenerate := withPlanningTimeout(ctx, planningTimeoutSeconds(flowCtx, defaultSubtaskGenerationTimeoutSeconds))
	defer cancelGenerate()

	err = stc.GenerateSubtasks(generateCtx)
	if err != nil {
		tw.handlePlanningFailure(ctx, err)
		return nil, fmt.Errorf("failed to generate subtasks: %w", err)
	}
	tw.logPlanningEvent(ctx, database.MsglogTypeDone, planningCompletedMessage)

	subtasks, err := flowCtx.DB.GetTaskSubtasks(ctx, task.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to get subtasks for task %d: %w", task.ID, err)
	}

	flowCtx.Publisher.TaskUpdated(ctx, task, subtasks)

	return tw, nil
}

func LoadTaskWorker(
	ctx context.Context,
	task database.Task,
	flowCtx *FlowContext,
	updater FlowUpdater,
) (TaskWorker, error) {
	ctx, span := obs.Observer.NewSpan(ctx, obs.SpanKindInternal, "controller.LoadTaskWorker")
	defer span.End()

	ctx = tools.PutAgentContext(ctx, database.MsgchainTypePrimaryAgent)
	taskCtx := &TaskContext{
		FlowContext: *flowCtx,
		TaskID:      task.ID,
		TaskTitle:   task.Title,
		TaskInput:   task.Input,
	}

	stc := NewSubtaskController(taskCtx)
	var completed, waiting bool
	switch task.Status {
	case database.TaskStatusFinished, database.TaskStatusFailed:
		completed = true
	case database.TaskStatusWaiting:
		waiting = true
	case database.TaskStatusRunning:
	case database.TaskStatusCreated:
		return nil, fmt.Errorf("task %d has created yet: loading aborted: %w", task.ID, ErrNothingToLoad)
	}

	tw := &taskWorker{
		mx:        &sync.RWMutex{},
		stc:       stc,
		taskCtx:   taskCtx,
		updater:   updater,
		completed: completed,
		waiting:   waiting,
	}

	if err := tw.stc.LoadSubtasks(ctx, task.ID, tw); err != nil {
		if errors.Is(err, ErrNothingToLoad) && (task.Status == database.TaskStatusWaiting || task.Status == database.TaskStatusRunning) {
			return nil, fmt.Errorf("task %d has no subtasks to restore: loading aborted: %w", task.ID, ErrNothingToLoad)
		}
		return nil, fmt.Errorf("failed to load subtasks for task %d: %w", task.ID, err)
	}

	return tw, nil
}

func (tw *taskWorker) GetTaskID() int64 {
	return tw.taskCtx.TaskID
}

func (tw *taskWorker) GetFlowID() int64 {
	return tw.taskCtx.FlowID
}

func (tw *taskWorker) GetUserID() int64 {
	return tw.taskCtx.UserID
}

func (tw *taskWorker) GetTitle() string {
	return tw.taskCtx.TaskTitle
}

func (tw *taskWorker) IsCompleted() bool {
	tw.mx.RLock()
	defer tw.mx.RUnlock()

	return tw.completed
}

func (tw *taskWorker) IsWaiting() bool {
	tw.mx.RLock()
	defer tw.mx.RUnlock()

	return tw.waiting
}

func (tw *taskWorker) GetStatus(ctx context.Context) (database.TaskStatus, error) {
	task, err := tw.taskCtx.DB.GetTask(ctx, tw.taskCtx.TaskID)
	if err != nil {
		return database.TaskStatusFailed, err
	}

	return task.Status, nil
}

// this function is exclusively change task internal properties "completed" and "waiting"
func (tw *taskWorker) SetStatus(ctx context.Context, status database.TaskStatus) error {
	task, err := tw.taskCtx.DB.UpdateTaskStatus(ctx, database.UpdateTaskStatusParams{
		Status: status,
		ID:     tw.taskCtx.TaskID,
	})
	if err != nil {
		return fmt.Errorf("failed to set task %d status: %w", tw.taskCtx.TaskID, err)
	}

	subtasks, err := tw.taskCtx.DB.GetTaskSubtasks(ctx, tw.taskCtx.TaskID)
	if err != nil {
		return fmt.Errorf("failed to get task %d subtasks: %w", tw.taskCtx.TaskID, err)
	}

	tw.taskCtx.Publisher.TaskUpdated(ctx, task, subtasks)

	tw.mx.Lock()
	defer tw.mx.Unlock()

	switch status {
	case database.TaskStatusRunning:
		tw.completed = false
		tw.waiting = false
		err = tw.updater.SetStatus(ctx, database.FlowStatusRunning)
	case database.TaskStatusWaiting:
		tw.completed = false
		tw.waiting = true
		err = tw.updater.SetStatus(ctx, database.FlowStatusWaiting)
	case database.TaskStatusFinished:
		tw.completed = true
		tw.waiting = false

		if tw.updater.ShouldAutoFinishOnTaskCompletion(ctx) {
			go tw.updater.Finish(context.Background())
		} else {
			err = tw.updater.SetStatus(ctx, database.FlowStatusWaiting)
		}
	case database.TaskStatusFailed:
		tw.completed = true
		tw.waiting = false
		err = tw.updater.SetStatus(ctx, database.FlowStatusFailed)
	default:
		// status Created is not possible to set by this call
		return fmt.Errorf("unsupported task status: %s", status)
	}
	if err != nil {
		return fmt.Errorf("failed to set flow status in back propagation: %w", err)
	}

	return nil
}

func (tw *taskWorker) logPlanningEvent(ctx context.Context, msgType database.MsglogType, message string) {
	if _, err := tw.taskCtx.MsgLog.PutTaskMsg(ctx, msgType, tw.taskCtx.TaskID, "", message); err != nil {
		logrus.WithError(err).WithField("task_id", tw.taskCtx.TaskID).Warn("failed to persist planning log event")
	}
}

func (tw *taskWorker) bootstrapLiveBrowser(ctx context.Context) {
	if tw == nil || tw.taskCtx == nil || tw.taskCtx.Browser == nil {
		return
	}
	if tw.taskCtx.Config == nil || strings.TrimSpace(tw.taskCtx.Config.PlaywrightServerURL) == "" {
		return
	}

	state, err := tw.taskCtx.Browser.EnsureSession(ctx, tw.taskCtx.FlowID, &tw.taskCtx.TaskInput)
	if err == nil && (state == nil || state.Success) {
		return
	}

	msg := "browser session initialization failed"
	switch {
	case err != nil:
		msg = summarizePlanningError(err)
	case state != nil && state.Error != "":
		msg = state.Error
	}

	if _, putErr := tw.taskCtx.MsgLog.PutFlowMsg(
		ctx,
		database.MsglogTypeAdvice,
		"",
		fmt.Sprintf("Live browser bootstrap failed: %s", msg),
	); putErr != nil {
		logrus.WithError(putErr).
			WithField("flow_id", tw.taskCtx.FlowID).
			WithField("task_id", tw.taskCtx.TaskID).
			Warn("failed to persist live browser bootstrap warning")
	}
}

func (tw *taskWorker) handlePlanningFailure(ctx context.Context, planningErr error) {
	taskStatus, flowStatus, message := classifyPlanningFailure(planningErr)
	tw.logPlanningEvent(ctx, database.MsglogTypeAdvice, message)

	statusCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if taskStatus == database.TaskStatusWaiting {
		if err := tw.SetStatus(statusCtx, taskStatus); err != nil {
			logrus.WithError(err).WithField("task_id", tw.taskCtx.TaskID).Warn("failed to set retryable planning failure status")
		}
		return
	}

	task, err := tw.taskCtx.DB.UpdateTaskStatus(statusCtx, database.UpdateTaskStatusParams{
		Status: taskStatus,
		ID:     tw.taskCtx.TaskID,
	})
	if err != nil {
		logrus.WithError(err).WithField("task_id", tw.taskCtx.TaskID).Warn("failed to persist terminal planning failure status")
	} else {
		subtasks, subtaskErr := tw.taskCtx.DB.GetTaskSubtasks(statusCtx, tw.taskCtx.TaskID)
		if subtaskErr != nil {
			logrus.WithError(subtaskErr).WithField("task_id", tw.taskCtx.TaskID).Warn("failed to load subtasks after planning failure")
		} else {
			tw.taskCtx.Publisher.TaskUpdated(statusCtx, task, subtasks)
		}
	}

	tw.mx.Lock()
	tw.completed = true
	tw.waiting = false
	tw.mx.Unlock()

	if err := tw.updater.SetStatus(statusCtx, flowStatus); err != nil {
		logrus.WithError(err).WithField("task_id", tw.taskCtx.TaskID).Warn("failed to propagate planning failure to flow status")
	}
}

func handlePreTaskPlanningFailure(ctx context.Context, flowCtx *FlowContext, updater FlowUpdater, planningErr error) {
	_, flowStatus, message := classifyPlanningFailure(planningErr)

	if _, err := flowCtx.MsgLog.PutFlowMsg(ctx, database.MsglogTypeAdvice, "", message); err != nil {
		logrus.WithError(err).WithField("flow_id", flowCtx.FlowID).Warn("failed to persist pre-task planning failure log")
	}

	statusCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := updater.SetStatus(statusCtx, flowStatus); err != nil {
		logrus.WithError(err).WithField("flow_id", flowCtx.FlowID).Warn("failed to propagate pre-task planning failure")
	}
}

func withPlanningTimeout(ctx context.Context, seconds int) (context.Context, context.CancelFunc) {
	if seconds <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}

const (
	defaultTaskTitleTimeoutSeconds         = 180
	defaultSubtaskGenerationTimeoutSeconds = 600
)

func planningTimeoutSeconds(flowCtx *FlowContext, fallback int) int {
	if flowCtx == nil || flowCtx.Config == nil {
		return fallback
	}
	switch fallback {
	case defaultTaskTitleTimeoutSeconds:
		if flowCtx.Config.TaskTitleTimeout > 0 {
			return flowCtx.Config.TaskTitleTimeout
		}
	case defaultSubtaskGenerationTimeoutSeconds:
		if flowCtx.Config.SubtaskGenerationTimeout > 0 {
			return flowCtx.Config.SubtaskGenerationTimeout
		}
	}
	return fallback
}

func classifyPlanningFailure(err error) (database.TaskStatus, database.FlowStatus, string) {
	if isRetryablePlanningFailure(err) {
		return database.TaskStatusWaiting, database.FlowStatusWaiting, fmt.Sprintf("Execution planning paused: %s", summarizePlanningError(err))
	}
	return database.TaskStatusFailed, database.FlowStatusFailed, fmt.Sprintf("Execution planning failed: %s", summarizePlanningError(err))
}

func isRetryablePlanningFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}

	lower := strings.ToLower(err.Error())
	retryableNeedles := []string{
		"request canceled",
		"request cancelled",
		"timeout",
		"timed out",
		"rate limit",
		"too many requests",
		"statuscode: 429",
		"status code: 429",
		"statuscode: 504",
		"status code: 504",
		"gateway timeout",
		"upstream",
		"temporarily unavailable",
		"connection reset",
	}
	for _, needle := range retryableNeedles {
		if strings.Contains(lower, needle) {
			return true
		}
	}

	return false
}

func summarizePlanningError(err error) string {
	if err == nil {
		return "unknown error"
	}

	msg := strings.TrimSpace(err.Error())
	msg = strings.ReplaceAll(msg, "\n", " ")
	msg = strings.Join(strings.Fields(msg), " ")
	if len(msg) > 220 {
		return msg[:220] + "..."
	}
	return msg
}

func (tw *taskWorker) GetResult(ctx context.Context) (string, error) {
	task, err := tw.taskCtx.DB.GetTask(ctx, tw.taskCtx.TaskID)
	if err != nil {
		return "", err
	}

	return task.Result, nil
}

func (tw *taskWorker) SetResult(ctx context.Context, result string) error {
	_, err := tw.taskCtx.DB.UpdateTaskResult(ctx, database.UpdateTaskResultParams{
		Result: result,
		ID:     tw.taskCtx.TaskID,
	})
	if err != nil {
		return fmt.Errorf("failed to set task %d result: %w", tw.taskCtx.TaskID, err)
	}

	return nil
}

func (tw *taskWorker) PutInput(ctx context.Context, input string) error {
	if !tw.IsWaiting() {
		return fmt.Errorf("task is not waiting")
	}

	for _, st := range tw.stc.ListSubtasks(ctx) {
		if !st.IsCompleted() && st.IsWaiting() {
			if err := st.PutInput(ctx, input); err != nil {
				return fmt.Errorf("failed to put input to subtask %d: %w", st.GetSubtaskID(), err)
			} else {
				break
			}
		}
	}

	return nil
}

func (tw *taskWorker) Run(ctx context.Context) error {
	ctx = tools.PutAgentContext(ctx, database.MsgchainTypePrimaryAgent)
	batchSize := tw.recommendedSubtaskBatchSize()

	for len(tw.stc.ListSubtasks(ctx)) < providers.TasksNumberLimit+3 {
		var batch []SubtaskWorker
		for i := 0; i < batchSize; i++ {
			st, err := tw.stc.PopSubtask(ctx, tw)
			if err != nil {
				tw.handleInterrupting(err)
				return err
			}
			if st == nil {
				break
			}
			batch = append(batch, st)
		}

		// empty queue for subtasks means that task is done
		if len(batch) == 0 {
			break
		}

		var wg sync.WaitGroup
		errCh := make(chan error, len(batch))

		for _, stWorker := range batch {
			wg.Add(1)
			go func(st SubtaskWorker) {
				defer wg.Done()
				if err := st.Run(ctx); err != nil {
					errCh <- err
				}
			}(stWorker)
		}

		wg.Wait()
		close(errCh)

		var firstErr error
		for err := range errCh {
			if firstErr == nil {
				firstErr = err
			}
		}

		if firstErr != nil {
			tw.handleInterrupting(firstErr)
			return firstErr
		}

		// pass through if task is waiting from back status propagation
		if tw.IsWaiting() {
			return nil
		} // otherwise phase is done

		if err := tw.stc.RefineSubtasks(ctx); err != nil {
			if errors.Is(err, context.Canceled) {
				ctx = context.Background()
			}
			// Refinement is a best-effort optimization of the already-persisted
			// subtask queue produced by the generator. A refiner failure (e.g. an
			// LLM timeout or route exhaustion) must NOT abort the whole task — we
			// log it and continue with the existing planned subtasks.
			logrus.WithContext(ctx).WithError(err).
				Warnf("subtask refinement failed for task %d; continuing with existing planned subtasks", tw.taskCtx.TaskID)
		}
	}

	jobResult, err := tw.taskCtx.Provider.GetTaskResult(ctx, tw.taskCtx.TaskID)
	if err != nil {
		tw.handleInterrupting(err)
		return fmt.Errorf("failed to get task %d result: %w", tw.taskCtx.TaskID, err)
	}

	var taskStatus database.TaskStatus
	if jobResult.Success {
		taskStatus = database.TaskStatusFinished
	} else {
		taskStatus = database.TaskStatusFailed
	}

	if err := tw.SetResult(ctx, jobResult.Result); err != nil {
		tw.handleInterrupting(err)
		return err
	}

	if err := tw.SetStatus(ctx, taskStatus); err != nil {
		tw.handleInterrupting(err)
		return err
	}

	format := database.MsglogResultFormatMarkdown
	_, err = tw.taskCtx.MsgLog.PutTaskMsgResult(
		ctx,
		database.MsglogTypeReport,
		tw.taskCtx.TaskID,
		"", // thinking is empty because agent can't return it
		tw.taskCtx.TaskTitle,
		jobResult.Result,
		format,
	)
	if err != nil {
		tw.handleInterrupting(err)
		return fmt.Errorf("failed to put report for task %d: %w", tw.taskCtx.TaskID, err)
	}

	return nil
}

func (tw *taskWorker) recommendedSubtaskBatchSize() int {
	if tw == nil || tw.taskCtx == nil {
		return defaultSubtaskBatchSize
	}

	if providers.ShouldUseSequentialSubtaskExecution(tw.taskCtx.TaskInput) {
		return sequentialSubtaskBatch
	}

	return defaultSubtaskBatchSize
}

// handleInterrupting sets this task (and the flow via taskWorker.SetStatus)
// to Waiting when err is context.Canceled or context.DeadlineExceeded. Skips if the task is
// already marked completed in memory (Finished/Failed) so we do not revive a finished task.
func (tw *taskWorker) handleInterrupting(err error) {
	if err == nil {
		return
	}
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return
	}
	if tw.IsCompleted() {
		return
	}

	resetCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if errSt := tw.SetStatus(resetCtx, database.TaskStatusWaiting); errSt != nil {
		logrus.WithError(errSt).Warn("failed to set task waiting after run interrupt")
	}
}

func (tw *taskWorker) Finish(ctx context.Context) error {
	if tw.IsCompleted() {
		return fmt.Errorf("task has already completed")
	}

	for _, st := range tw.stc.ListSubtasks(ctx) {
		if !st.IsCompleted() {
			if err := st.Finish(ctx); err != nil {
				return err
			}
		}
	}

	if err := tw.SetStatus(ctx, database.TaskStatusFinished); err != nil {
		return err
	}

	return nil
}
