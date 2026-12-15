package main

// The pipeline hold, for the top bar's *Pipeline starts* dot and dialog
// (jetsclient_ide/src/shell). The hold itself, and why it is a Systems
// Manager parameter, is jets/pipelinehold.
//
//   - status: any signed-in user. Whether this deployment has a hold, whether
//     it is on, who set it, since when and why, how many tasks are pending, and
//     whether the caller may change it.
//   - set: the pipeline_hold capability (designated_admin). Turns the hold on
//     or off; off with start_pending, starts the pending tasks at once rather
//     than at the next StartPendingTasks.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/artisoft-io/jetstore/jets/datatable"
	"github.com/artisoft-io/jetstore/jets/pipelinehold"
	"github.com/artisoft-io/jetstore/jets/reportedevent"
	"github.com/artisoft-io/jetstore/jets/user"
	"go.uber.org/zap"
)

// PipelineHoldCapability is the capability to set and release the hold.
const PipelineHoldCapability = "pipeline_hold"

// PipelineHoldAction is the request.
type PipelineHoldAction struct {
	Action       string `json:"action"`
	Held         bool   `json:"held"`
	Reason       string `json:"reason"`
	StartPending bool   `json:"start_pending"`
}

// The hold's functions, variables so that a test needs no Systems Manager.
var (
	holdAvailable = pipelinehold.Available
	holdGet       = pipelinehold.Get
	holdSet       = pipelinehold.Set
	holdClear     = pipelinehold.Clear
)

// DoPipelineHoldAction serves /pipelineHold.
func (server *Server) DoPipelineHoldAction(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		ERROR(w, http.StatusUnprocessableEntity, err)
		return
	}
	token := user.ExtractToken(r)
	userEmail, _ := user.ExtractTokenID(token)

	jetsUser, err := user.GetUserByToken(server.dbpool, token)
	if err != nil {
		log.Printf("while GetUserByToken: %v", err)
		ERROR(w, http.StatusUnauthorized, errors.New("error: unauthorized, cannot get user info"))
		return
	}
	action := PipelineHoldAction{}
	if err = json.Unmarshal(body, &action); err != nil {
		ERROR(w, http.StatusUnprocessableEntity, err)
		return
	}
	canChange := jetsUser.HasCapability(PipelineHoldCapability)

	switch action.Action {
	case "status":
	case "set":
		// Audited here rather than on every request: the top bar asks for the
		// status every 30 seconds for each signed-in user.
		server.AuditLogger.Info(string(body), zap.String("user", userEmail),
			zap.String("time", time.Now().Format(time.RFC3339)))
		if !canChange {
			log.Printf("user %s attempted to change the pipeline hold without the %s capability",
				userEmail, PipelineHoldCapability)
			ERROR(w, http.StatusForbidden,
				errors.New("error: unauthorized, changing the pipeline hold needs the pipeline_hold capability"))
			return
		}
		if !holdAvailable() {
			ERROR(w, http.StatusConflict, pipelinehold.ErrNotConfigured)
			return
		}
		if action.Held {
			_, err = holdSet(r.Context(), userEmail, action.Reason)
		} else {
			err = holdClear(r.Context())
		}
		if err != nil {
			log.Printf("Error: %v", err)
			ERROR(w, http.StatusInternalServerError, err)
			return
		}
		log.Printf("Pipeline hold set to %v by %s (reason %q)", action.Held, userEmail, action.Reason)
		holdWatch.saw(action.Held)
		if !action.Held && action.StartPending {
			if err = server.startPending(); err != nil {
				log.Printf("Error: %v", err)
				ERROR(w, http.StatusInternalServerError, err)
				return
			}
		}
	default:
		ERROR(w, http.StatusBadRequest, errors.New("error: unknown pipeline hold action"))
		return
	}

	results, err := server.pipelineHoldStatus(r.Context(), canChange)
	if err != nil {
		log.Printf("Error: %v", err)
		ERROR(w, http.StatusInternalServerError, err)
		return
	}
	addToken(r, results)
	JSON(w, http.StatusOK, results)
}

// pipelineHoldStatus is the status answer.
func (server *Server) pipelineHoldStatus(ctx context.Context, canChange bool) (*map[string]any, error) {
	results := map[string]any{
		"available": holdAvailable(), "held": false, "held_by": "", "since": "", "reason": "",
		"pending_count": 0, "can_change": canChange,
	}
	if !holdAvailable() {
		return &results, nil
	}
	h, err := holdGet(ctx)
	if err != nil {
		return nil, err
	}
	results["held"], results["held_by"], results["since"], results["reason"] = h.Held, h.HeldBy, h.Since, h.Reason
	// Counted as StartPendingTasks selects them, as start_pending_tasks counts
	// them (api_tables.go).
	pending, _, err := datatable.NewDataTableContext(server.dbpool, globalDevMode, *usingSshTunnel, unitTestDir, adminEmail).
		GetTaskThrottlingInfo("pending")
	if err != nil {
		return nil, err
	}
	results["pending_count"] = pending
	return &results, nil
}

// startPending starts the pending tasks, as the hourly sweep does.
func (server *Server) startPending() error {
	return datatable.NewDataTableContext(server.dbpool, globalDevMode, *usingSshTunnel, unitTestDir, adminEmail).StartPendingTasks()
}

// holdWatchInterval is how often the apiserver reads the hold.
const holdWatchInterval = time.Minute

// holdWatcher remembers the hold as last seen, to notice its release.
type holdWatcher struct {
	mu   sync.Mutex
	held bool
}

var holdWatch holdWatcher

// saw records the hold's state and reports whether it went from on to off.
func (h *holdWatcher) saw(held bool) (released bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	released = h.held && !held
	h.held = held
	return released
}

// watchPipelineHold starts the pending tasks within a minute of the hold being
// released by something other than this apiserver, the upgrade script first:
// otherwise they would wait for the hourly sweep (Start, server.go) or the next
// status update. A release through /pipelineHold is seen there and not here.
// A failed read is logged and leaves the last state.
func (server *Server) watchPipelineHold() {
	if !holdAvailable() || globalDevMode {
		return
	}
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			h, err := holdGet(ctx)
			cancel()
			if err != nil {
				log.Printf("Warning: while watching the pipeline hold: %v", err)
			} else if holdWatch.saw(h.Held) {
				log.Println("The pipeline hold was released: starting the pending tasks")
				if err = server.startPending(); err != nil {
					log.Printf("Warning: while starting the pending tasks after the hold was released: %v", err)
					server.report(reportedevent.SeverityWarning, reportedevent.PendingTasksNotStarted,
						map[string]any{"error": err.Error(), "trigger": "pipeline_hold_released"},
						"the pending pipelines were not started when the pipeline hold was released; the next status "+
							"update or the hourly start tries again: %v", err)
				}
			}
			time.Sleep(holdWatchInterval)
		}
	}()
}
