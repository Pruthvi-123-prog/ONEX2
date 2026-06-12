package controller

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"sync"

	"pentagi/pkg/config"
	"pentagi/pkg/database"
	"pentagi/pkg/docker"
	"pentagi/pkg/flowbrowser"
	"pentagi/pkg/graph/subscriptions"
	"pentagi/pkg/providers"
	"pentagi/pkg/providers/provider"
	"pentagi/pkg/tools"

	"github.com/sirupsen/logrus"
)

var (
	ErrFlowNotFound       = fmt.Errorf("flow not found")
	ErrFlowAlreadyStopped = fmt.Errorf("flow already stopped")
)

type FlowController interface {
	CreateFlow(
		ctx context.Context,
		userID int64,
		input string,
		prvname provider.ProviderName,
		prvtype provider.ProviderType,
		functions *tools.Functions,
		resources []database.UserResource,
	) (FlowWorker, error)
	CreateAssistant(
		ctx context.Context,
		userID int64,
		flowID int64,
		input string,
		useAgents bool,
		prvname provider.ProviderName,
		prvtype provider.ProviderType,
		functions *tools.Functions,
		resources []database.UserResource,
	) (AssistantWorker, error)
	LoadFlows(ctx context.Context) error
	ListFlows(ctx context.Context) []FlowWorker
	GetFlow(ctx context.Context, flowID int64) (FlowWorker, error)
	StopFlow(ctx context.Context, flowID int64) error
	FinishFlow(ctx context.Context, flowID int64) error
	RenameFlow(ctx context.Context, flowID int64, title string) error
}

type flowController struct {
	db      database.Querier
	mx      *sync.Mutex
	cfg     *config.Config
	flows   map[int64]FlowWorker
	docker  docker.DockerClient
	provs   providers.ProviderController
	subs    subscriptions.SubscriptionsController
	alc     AgentLogController
	mlc     MsgLogController
	aslc    AssistantLogController
	slc     SearchLogController
	tlc     TermLogController
	vslc    VectorStoreLogController
	tclc    ToolCallLogController
	sc      ScreenshotController
	browser flowbrowser.Service
}

func NewFlowController(
	db database.Querier,
	cfg *config.Config,
	docker docker.DockerClient,
	provs providers.ProviderController,
	subs subscriptions.SubscriptionsController,
) FlowController {
	return &flowController{
		db:      db,
		mx:      &sync.Mutex{},
		cfg:     cfg,
		flows:   make(map[int64]FlowWorker),
		docker:  docker,
		provs:   provs,
		subs:    subs,
		alc:     NewAgentLogController(db),
		mlc:     NewMsgLogController(db),
		aslc:    NewAssistantLogController(db),
		slc:     NewSearchLogController(db),
		tlc:     NewTermLogController(db),
		vslc:    NewVectorStoreLogController(db),
		tclc:    NewToolCallLogController(db),
		sc:      NewScreenshotController(db),
		browser: flowbrowser.NewService(db, cfg.PlaywrightServerURL),
	}
}

func (fc *flowController) LoadFlows(ctx context.Context) error {
	flows, err := fc.db.GetFlows(ctx)
	if err != nil {
		return fmt.Errorf("failed to load flows: %w", err)
	}

	for _, flow := range flows {
		flow, shouldLoad, err := fc.prepareFlowForLoad(ctx, flow)
		if err != nil {
			logrus.WithContext(ctx).WithError(err).Errorf("failed to load flow %d", flow.ID)
			continue
		}
		if !shouldLoad {
			continue
		}

		fw, err := LoadFlowWorker(ctx, flow, fc.newFlowWorkerCtx())
		if err != nil {
			if errors.Is(err, ErrNothingToLoad) {
				continue
			}

			logrus.WithContext(ctx).WithError(err).Errorf("failed to load flow %d", flow.ID)
			continue
		}

		fc.flows[flow.ID] = fw
	}

	return nil
}

func (fc *flowController) newFlowWorkerCtx() flowWorkerCtx {
	return flowWorkerCtx{
		db:      fc.db,
		cfg:     fc.cfg,
		browser: fc.browser,
		docker:  fc.docker,
		provs:   fc.provs,
		subs:    fc.subs,
		flowProviderControllers: flowProviderControllers{
			mlc:  fc.mlc,
			aslc: fc.aslc,
			alc:  fc.alc,
			slc:  fc.slc,
			tlc:  fc.tlc,
			vslc: fc.vslc,
			tclc: fc.tclc,
			sc:   fc.sc,
		},
	}
}

func (fc *flowController) prepareFlowForLoad(
	ctx context.Context,
	flow database.Flow,
) (database.Flow, bool, error) {
	switch flow.Status {
	case database.FlowStatusRunning, database.FlowStatusWaiting:
		return flow, true, nil
	case database.FlowStatusCreated:
		if _, err := fc.db.GetFlowPrimaryContainer(ctx, flow.ID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return flow, false, nil
			}

			return flow, false, fmt.Errorf("failed to inspect flow %d primary container: %w", flow.ID, err)
		}

		recoveredFlow, err := fc.db.UpdateFlowStatus(ctx, database.UpdateFlowStatusParams{
			ID:     flow.ID,
			Status: database.FlowStatusWaiting,
		})
		if err != nil {
			return flow, false, fmt.Errorf("failed to recover flow %d status: %w", flow.ID, err)
		}

		return recoveredFlow, true, nil
	default:
		return flow, false, nil
	}
}

func (fc *flowController) ensureFlowLoadedLocked(ctx context.Context, flowID int64) (FlowWorker, error) {
	if flow, ok := fc.flows[flowID]; ok {
		return flow, nil
	}

	dbFlow, err := fc.db.GetFlow(ctx, flowID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFlowNotFound
		}

		return nil, fmt.Errorf("failed to get flow %d from DB: %w", flowID, err)
	}

	dbFlow, shouldLoad, err := fc.prepareFlowForLoad(ctx, dbFlow)
	if err != nil {
		return nil, err
	}
	if !shouldLoad {
		return nil, ErrFlowNotFound
	}

	fw, err := LoadFlowWorker(ctx, dbFlow, fc.newFlowWorkerCtx())
	if err != nil {
		if errors.Is(err, ErrNothingToLoad) {
			return nil, ErrFlowNotFound
		}

		return nil, fmt.Errorf("failed to load flow %d: %w", flowID, err)
	}

	fc.flows[flowID] = fw

	return fw, nil
}

func (fc *flowController) CreateFlow(
	ctx context.Context,
	userID int64,
	input string,
	prvname provider.ProviderName,
	prvtype provider.ProviderType,
	functions *tools.Functions,
	resources []database.UserResource,
) (FlowWorker, error) {
	fc.mx.Lock()
	defer fc.mx.Unlock()

	fw, err := NewFlowWorker(ctx, newFlowWorkerCtx{
		userID:    userID,
		input:     input,
		prvname:   prvname,
		prvtype:   prvtype,
		functions: functions,
		resources: resources,
		flowWorkerCtx: flowWorkerCtx{
			db:     fc.db,
			cfg:    fc.cfg,
			docker: fc.docker,
			provs:  fc.provs,
			subs:   fc.subs,
			flowProviderControllers: flowProviderControllers{
				mlc:  fc.mlc,
				aslc: fc.aslc,
				alc:  fc.alc,
				slc:  fc.slc,
				tlc:  fc.tlc,
				vslc: fc.vslc,
				tclc: fc.tclc,
				sc:   fc.sc,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create flow worker: %w", err)
	}

	fc.flows[fw.GetFlowID()] = fw

	return fw, nil
}

func (fc *flowController) CreateAssistant(
	ctx context.Context,
	userID int64,
	flowID int64,
	input string,
	useAgents bool,
	prvname provider.ProviderName,
	prvtype provider.ProviderType,
	functions *tools.Functions,
	resources []database.UserResource,
) (AssistantWorker, error) {
	fc.mx.Lock()
	defer fc.mx.Unlock()

	var (
		fw  FlowWorker
		ok  bool
		err error
	)

	flowWorkerCtx := flowWorkerCtx{
		db:     fc.db,
		cfg:    fc.cfg,
		docker: fc.docker,
		provs:  fc.provs,
		subs:   fc.subs,
		flowProviderControllers: flowProviderControllers{
			mlc:  fc.mlc,
			aslc: fc.aslc,
			alc:  fc.alc,
			slc:  fc.slc,
			tlc:  fc.tlc,
			vslc: fc.vslc,
			tclc: fc.tclc,
			sc:   fc.sc,
		},
	}

	newFlow := func() error {
		fw, err = NewFlowWorker(ctx, newFlowWorkerCtx{
			userID:        userID,
			input:         input,
			dryRun:        true,
			prvname:       prvname,
			prvtype:       prvtype,
			functions:     functions,
			flowWorkerCtx: flowWorkerCtx,
		})
		if err != nil {
			return fmt.Errorf("failed to create flow worker: %w", err)
		}

		fc.flows[fw.GetFlowID()] = fw
		flowID = fw.GetFlowID()
		fw.SetStatus(ctx, database.FlowStatusWaiting)

		return nil
	}

	loadFlow := func() error {
		flow, err := fc.db.UpdateFlowStatus(ctx, database.UpdateFlowStatusParams{
			ID:     flowID,
			Status: database.FlowStatusWaiting,
		})
		if err != nil {
			return fmt.Errorf("failed to renew flow %d status: %w", flowID, err)
		}

		fw, err = LoadFlowWorker(ctx, flow, flowWorkerCtx)
		if err != nil {
			return fmt.Errorf("failed to load flow %d: %w", flowID, err)
		}

		fc.flows[flowID] = fw

		return nil
	}

	if flowID == 0 {
		if err := newFlow(); err != nil {
			return nil, err
		}
	} else if fw, ok = fc.flows[flowID]; ok {
		status, err := fw.GetStatus(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to get flow %d status: %w", flowID, err)
		}

		switch status {
		case database.FlowStatusCreated:
			return nil, fmt.Errorf("flow %d is not completed", flowID)
		case database.FlowStatusFinished, database.FlowStatusFailed:
			if err := loadFlow(); err != nil {
				return nil, err
			}
		case database.FlowStatusRunning, database.FlowStatusWaiting:
			break
		default:
			return nil, fmt.Errorf("flow %d is in unknown status: %s", flowID, status)
		}
	} else {
		if err := loadFlow(); err != nil {
			return nil, err
		}
	}

	if fw == nil { // just double check, this should never happen
		return nil, fmt.Errorf("unexpected error: flow %d not found", flowID)
	}

	aw, err := NewAssistantWorker(ctx, newAssistantWorkerCtx{
		userID:        userID,
		flowID:        flowID,
		input:         input,
		prvname:       prvname,
		prvtype:       prvtype,
		useAgents:     useAgents,
		functions:     functions,
		resources:     resources,
		fw:            fw,
		flowWorkerCtx: flowWorkerCtx,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create assistant: %w", err)
	}

	if err = fw.AddAssistant(ctx, aw); err != nil {
		return nil, fmt.Errorf("failed to add assistant to flow: %w", err)
	}

	return aw, nil
}

func (fc *flowController) ListFlows(ctx context.Context) []FlowWorker {
	fc.mx.Lock()
	defer fc.mx.Unlock()

	flows := make([]FlowWorker, 0)
	for _, flow := range fc.flows {
		flows = append(flows, flow)
	}

	sort.Slice(flows, func(i, j int) bool {
		return flows[i].GetFlowID() < flows[j].GetFlowID()
	})

	return flows
}

func (fc *flowController) GetFlow(ctx context.Context, flowID int64) (FlowWorker, error) {
	fc.mx.Lock()
	defer fc.mx.Unlock()

	return fc.ensureFlowLoadedLocked(ctx, flowID)
}

func (fc *flowController) StopFlow(ctx context.Context, flowID int64) error {
	fc.mx.Lock()
	defer fc.mx.Unlock()

	flow, err := fc.ensureFlowLoadedLocked(ctx, flowID)
	if err != nil {
		if errors.Is(err, ErrFlowNotFound) {
			dbFlow, dbErr := fc.db.GetFlow(ctx, flowID)
			if dbErr != nil {
				return err
			}
			if dbFlow.Status == database.FlowStatusCreated {
				return fc.updateDetachedFlowStatusLocked(ctx, dbFlow, database.FlowStatusFailed)
			}
		}

		return err
	}

	err = flow.Stop(ctx)
	if err != nil {
		return fmt.Errorf("failed to stop flow %d: %w", flowID, err)
	}

	return nil
}

func (fc *flowController) FinishFlow(ctx context.Context, flowID int64) error {
	fc.mx.Lock()
	defer fc.mx.Unlock()

	flow, err := fc.ensureFlowLoadedLocked(ctx, flowID)
	if err != nil {
		if errors.Is(err, ErrFlowNotFound) {
			dbFlow, dbErr := fc.db.GetFlow(ctx, flowID)
			if dbErr != nil {
				return err
			}
			if dbFlow.Status == database.FlowStatusCreated {
				return fc.updateDetachedFlowStatusLocked(ctx, dbFlow, database.FlowStatusFinished)
			}
		}

		return err
	}

	err = flow.Finish(ctx)
	if err != nil {
		return fmt.Errorf("failed to finish flow %d: %w", flowID, err)
	}

	delete(fc.flows, flowID)

	return nil
}

func (fc *flowController) RenameFlow(ctx context.Context, flowID int64, title string) error {
	fc.mx.Lock()
	defer fc.mx.Unlock()

	flow, err := fc.ensureFlowLoadedLocked(ctx, flowID)
	if err != nil {
		return err
	}

	return flow.Rename(ctx, title)
}

func (fc *flowController) updateDetachedFlowStatusLocked(
	ctx context.Context,
	flow database.Flow,
	status database.FlowStatus,
) error {
	updatedFlow, err := fc.db.UpdateFlowStatus(ctx, database.UpdateFlowStatusParams{
		ID:     flow.ID,
		Status: status,
	})
	if err != nil {
		return fmt.Errorf("failed to update detached flow %d status: %w", flow.ID, err)
	}

	containers, err := fc.db.GetFlowContainers(ctx, flow.ID)
	if err != nil {
		return fmt.Errorf("failed to get detached flow %d containers: %w", flow.ID, err)
	}

	fc.subs.NewFlowPublisher(updatedFlow.UserID, updatedFlow.ID).FlowUpdated(ctx, updatedFlow, containers)

	return nil
}
