package controller

import (
	"context"
	"errors"
	"strings"
	"testing"

	"pentagi/pkg/config"
	"pentagi/pkg/database"
	"pentagi/pkg/flowbrowser"
	"pentagi/pkg/graph/subscriptions"
	"pentagi/pkg/providers"
	"pentagi/pkg/tools"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type startupTestDB struct {
	database.Querier
	nextTaskID    int64
	nextSubtaskID int64
	tasks         map[int64]database.Task
	subtasks      map[int64][]database.Subtask
}

func newStartupTestDB() *startupTestDB {
	return &startupTestDB{
		nextTaskID:    1,
		nextSubtaskID: 1,
		tasks:         make(map[int64]database.Task),
		subtasks:      make(map[int64][]database.Subtask),
	}
}

func (db *startupTestDB) CreateTask(ctx context.Context, arg database.CreateTaskParams) (database.Task, error) {
	task := database.Task{
		ID:     db.nextTaskID,
		Status: arg.Status,
		Title:  arg.Title,
		Input:  arg.Input,
		FlowID: arg.FlowID,
	}
	db.nextTaskID++
	db.tasks[task.ID] = task
	return task, nil
}

func (db *startupTestDB) UpdateTaskStatus(ctx context.Context, arg database.UpdateTaskStatusParams) (database.Task, error) {
	task := db.tasks[arg.ID]
	task.Status = arg.Status
	db.tasks[arg.ID] = task
	return task, nil
}

func (db *startupTestDB) GetTaskSubtasks(ctx context.Context, taskID int64) ([]database.Subtask, error) {
	return append([]database.Subtask(nil), db.subtasks[taskID]...), nil
}

func (db *startupTestDB) CreateSubtask(ctx context.Context, arg database.CreateSubtaskParams) (database.Subtask, error) {
	subtask := database.Subtask{
		ID:          db.nextSubtaskID,
		TaskID:      arg.TaskID,
		Status:      arg.Status,
		Title:       arg.Title,
		Description: arg.Description,
	}
	db.nextSubtaskID++
	db.subtasks[arg.TaskID] = append(db.subtasks[arg.TaskID], subtask)
	return subtask, nil
}

func (db *startupTestDB) GetTask(ctx context.Context, taskID int64) (database.Task, error) {
	task, ok := db.tasks[taskID]
	if !ok {
		return database.Task{}, errors.New("task not found")
	}
	return task, nil
}

func (db *startupTestDB) UpdateTaskResult(ctx context.Context, arg database.UpdateTaskResultParams) (database.Task, error) {
	task := db.tasks[arg.ID]
	task.Result = arg.Result
	db.tasks[arg.ID] = task
	return task, nil
}

type startupTestProvider struct {
	providers.FlowProvider
	title string
	plan  []tools.SubtaskInfo
	err   error
}

func (p *startupTestProvider) GetTaskTitle(ctx context.Context, input string) (string, error) {
	if p.title == "" {
		return "Generated title", nil
	}
	return p.title, nil
}

func (p *startupTestProvider) GenerateSubtasks(ctx context.Context, taskID int64) ([]tools.SubtaskInfo, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.plan, nil
}

func (p *startupTestProvider) RefineSubtasks(ctx context.Context, taskID int64) ([]tools.SubtaskInfo, error) {
	return nil, nil
}

func (p *startupTestProvider) GetTaskResult(ctx context.Context, taskID int64) (*tools.TaskResult, error) {
	return &tools.TaskResult{Success: true, Result: "ok"}, nil
}

type startupTestMsgLog struct {
	FlowMsgLogWorker
	entries []string
}

func (m *startupTestMsgLog) PutTaskMsg(ctx context.Context, msgType database.MsglogType, taskID int64, thinking, msg string) (int64, error) {
	m.entries = append(m.entries, string(msgType)+":"+msg)
	return int64(len(m.entries)), nil
}

func (m *startupTestMsgLog) PutTaskMsgResult(
	ctx context.Context,
	msgType database.MsglogType,
	taskID int64,
	thinking, msg, result string,
	resultFormat database.MsglogResultFormat,
) (int64, error) {
	m.entries = append(m.entries, string(msgType)+":"+msg+":"+result)
	return int64(len(m.entries)), nil
}

func (m *startupTestMsgLog) PutFlowMsg(ctx context.Context, msgType database.MsglogType, thinking, msg string) (int64, error) {
	m.entries = append(m.entries, string(msgType)+":"+msg)
	return int64(len(m.entries)), nil
}

type startupTestPublisher struct {
	subscriptions.FlowPublisher
	taskCreated int
	taskUpdated int
}

func (p *startupTestPublisher) TaskCreated(ctx context.Context, task database.Task, subtasks []database.Subtask) {
	p.taskCreated++
}

func (p *startupTestPublisher) TaskUpdated(ctx context.Context, task database.Task, subtasks []database.Subtask) {
	p.taskUpdated++
}

type startupTestUpdater struct {
	FlowUpdater
	statuses []database.FlowStatus
}

func (u *startupTestUpdater) SetStatus(ctx context.Context, status database.FlowStatus) error {
	u.statuses = append(u.statuses, status)
	return nil
}

func (u *startupTestUpdater) ShouldAutoFinishOnTaskCompletion(ctx context.Context) bool {
	return false
}

func (u *startupTestUpdater) Finish(ctx context.Context) error {
	return nil
}

type startupTestBrowser struct {
	flowbrowser.Service
	calls  int
	err    error
	flowID int64
	input  string
	state  *flowbrowser.ViewState
}

func (b *startupTestBrowser) EnsureSession(ctx context.Context, flowID int64, inputOverride *string) (*flowbrowser.ViewState, error) {
	b.calls++
	b.flowID = flowID
	if inputOverride != nil {
		b.input = *inputOverride
	}
	if b.state != nil {
		return b.state, b.err
	}

	return &flowbrowser.ViewState{Success: true, Connected: true, Bootstrapped: true, Eligible: true}, b.err
}

func (b *startupTestBrowser) GetScreenshot(ctx context.Context, flowID int64) (*flowbrowser.ViewState, error) {
	return nil, nil
}

func (b *startupTestBrowser) GetState(ctx context.Context, flowID int64) (*flowbrowser.ViewState, error) {
	return nil, nil
}

func (b *startupTestBrowser) CloseSession(ctx context.Context, flowID int64) error {
	return nil
}

func buildFlowContext(
	db *startupTestDB,
	provider providers.FlowProvider,
	msgLog FlowMsgLogWorker,
	publisher subscriptions.FlowPublisher,
	browser flowbrowser.Service,
) *FlowContext {
	return &FlowContext{
		DB:        db,
		Config:    &config.Config{PlaywrightServerURL: "http://playwright.local", TaskTitleTimeout: 1, SubtaskGenerationTimeout: 1},
		UserID:    1,
		FlowID:    99,
		Browser:   browser,
		Provider:  provider,
		MsgLog:    msgLog,
		Publisher: publisher,
	}
}

func TestNewTaskWorkerMarksTaskRunningDuringPlanning(t *testing.T) {
	db := newStartupTestDB()
	provider := &startupTestProvider{
		title: "Plan the target",
		plan: []tools.SubtaskInfo{
			{Title: "Recon", Description: "Enumerate the application"},
		},
	}
	msgLog := &startupTestMsgLog{}
	publisher := &startupTestPublisher{}
	updater := &startupTestUpdater{}
	browser := &startupTestBrowser{}

	tw, err := NewTaskWorker(context.Background(), buildFlowContext(db, provider, msgLog, publisher, browser), "test input", updater)
	require.NoError(t, err)
	require.NotNil(t, tw)

	task := db.tasks[tw.GetTaskID()]
	assert.Equal(t, database.TaskStatusRunning, task.Status)
	assert.Equal(t, []database.FlowStatus{database.FlowStatusRunning}, updater.statuses)
	assert.Equal(t, 1, publisher.taskCreated)
	assert.GreaterOrEqual(t, publisher.taskUpdated, 2)
	assert.Equal(t, 1, browser.calls)
	assert.Equal(t, int64(99), browser.flowID)
	assert.Equal(t, "test input", browser.input)
	assert.Contains(t, strings.Join(msgLog.entries, "\n"), planningStartedMessage)
	assert.Contains(t, strings.Join(msgLog.entries, "\n"), planningCompletedMessage)
}

func TestNewTaskWorkerRetryablePlanningFailureMovesTaskWaiting(t *testing.T) {
	db := newStartupTestDB()
	provider := &startupTestProvider{
		title: "Plan the target",
		err:   errors.New("statuscode: 504 upstream timeout"),
	}
	msgLog := &startupTestMsgLog{}
	publisher := &startupTestPublisher{}
	updater := &startupTestUpdater{}
	browser := &startupTestBrowser{}

	tw, err := NewTaskWorker(context.Background(), buildFlowContext(db, provider, msgLog, publisher, browser), "test input", updater)
	require.Error(t, err)
	assert.Nil(t, tw)

	task := db.tasks[1]
	assert.Equal(t, database.TaskStatusWaiting, task.Status)
	assert.Equal(t, []database.FlowStatus{database.FlowStatusRunning, database.FlowStatusWaiting}, updater.statuses)
	assert.Contains(t, strings.Join(msgLog.entries, "\n"), "Execution planning paused")
}

func TestNewTaskWorkerFatalPlanningFailureMovesTaskFailed(t *testing.T) {
	db := newStartupTestDB()
	provider := &startupTestProvider{
		title: "Plan the target",
		err:   errors.New("invalid planner output"),
	}
	msgLog := &startupTestMsgLog{}
	publisher := &startupTestPublisher{}
	updater := &startupTestUpdater{}
	browser := &startupTestBrowser{}

	tw, err := NewTaskWorker(context.Background(), buildFlowContext(db, provider, msgLog, publisher, browser), "test input", updater)
	require.Error(t, err)
	assert.Nil(t, tw)

	task := db.tasks[1]
	assert.Equal(t, database.TaskStatusFailed, task.Status)
	assert.Equal(t, []database.FlowStatus{database.FlowStatusRunning, database.FlowStatusFailed}, updater.statuses)
	assert.Contains(t, strings.Join(msgLog.entries, "\n"), "Execution planning failed")
}

func TestLoadTaskWorkerWaitingWithoutSubtasksIsSkipped(t *testing.T) {
	db := newStartupTestDB()
	task := database.Task{
		ID:     7,
		Status: database.TaskStatusWaiting,
		Title:  "Pending planning",
		Input:  "test input",
		FlowID: 99,
	}
	db.tasks[task.ID] = task

	flowCtx := buildFlowContext(db, &startupTestProvider{}, &startupTestMsgLog{}, &startupTestPublisher{}, nil)
	tw, err := LoadTaskWorker(context.Background(), task, flowCtx, &startupTestUpdater{})
	require.Error(t, err)
	assert.Nil(t, tw)
	assert.ErrorIs(t, err, ErrNothingToLoad)
}

func TestNewTaskWorkerBootstrapFailureDoesNotAbortPlanning(t *testing.T) {
	db := newStartupTestDB()
	provider := &startupTestProvider{
		title: "Plan the target",
		plan: []tools.SubtaskInfo{
			{Title: "Recon", Description: "Enumerate the application"},
		},
	}
	msgLog := &startupTestMsgLog{}
	publisher := &startupTestPublisher{}
	updater := &startupTestUpdater{}
	browser := &startupTestBrowser{err: errors.New("playwright session init failed")}

	tw, err := NewTaskWorker(context.Background(), buildFlowContext(db, provider, msgLog, publisher, browser), "test input", updater)
	require.NoError(t, err)
	require.NotNil(t, tw)

	assert.Contains(t, strings.Join(msgLog.entries, "\n"), "Live browser bootstrap failed")
}

var (
	_ providers.FlowProvider      = (*startupTestProvider)(nil)
	_ subscriptions.FlowPublisher = (*startupTestPublisher)(nil)
)
