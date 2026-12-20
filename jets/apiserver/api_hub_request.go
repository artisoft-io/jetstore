package main

// The hub's request endpoint, /hubRequest, for the Hub requests screen
// (jetsclient_ide/src/hubrequests). One POST route with an action name, shaped
// as /runbook is. Every action needs the hub_request capability, checked here,
// and a stack deployed as a hub (JETS_HUB_ENABLED); the control itself is
// jets/hub/control.
//
//   - list_spokes: the spokes a request may be addressed to, the hub's direct
//     ones.
//   - list_requests: the hub's requests, newest first, each with its ack and
//     its released result as received.
//   - propose: a request to run a runbook on a spoke, with its parameters. The
//     spoke decides whether it runs, and a person there releases its result.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/artisoft-io/jetstore/jets/hub/control"
	"github.com/artisoft-io/jetstore/jets/user"
	"go.uber.org/zap"
)

// HubRequestAction is the request envelope; fields are read per action.
type HubRequestAction struct {
	Action     string                     `json:"action"`
	StackID    string                     `json:"stack_id"`
	Runbook    string                     `json:"runbook"`
	Parameters map[string]json.RawMessage `json:"parameters"`
	Limit      int                        `json:"limit"`
}

// hubRequestOps is what the endpoint needs of the hub's control.
type hubRequestOps interface {
	ListSpokes() map[string]any
	ListRequests(ctx context.Context, limit int) (map[string]any, error)
	Propose(ctx context.Context, email, stackID, name string, params map[string]json.RawMessage) (map[string]any, error)
}

// currentHubRequestOps is the hub's control, nil on a stack that is not a hub.
var currentHubRequestOps = func() hubRequestOps {
	if h := control.CurrentHub(); h != nil {
		return h
	}
	return nil
}

// DoHubRequestAction is the /hubRequest handler. Authentication is authh's.
func (server *Server) DoHubRequestAction(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		ERROR(w, http.StatusUnprocessableEntity, err)
		return
	}
	token := user.ExtractToken(r)
	userEmail, _ := user.ExtractTokenID(token)
	server.AuditLogger.Info(string(body), zap.String("user", userEmail),
		zap.String("time", time.Now().Format(time.RFC3339)))
	jetsUser, err := user.GetUserByToken(server.dbpool, token)
	if err != nil {
		log.Printf("while GetUserByToken: %v", err)
		ERROR(w, http.StatusUnauthorized, errors.New("error: unauthorized, cannot get user info"))
		return
	}
	if !jetsUser.HasCapability(control.RequestCapability) {
		log.Printf("user %s attempted a hub request action without the %s capability", userEmail, control.RequestCapability)
		ERROR(w, http.StatusForbidden, errors.New("error: unauthorized, user do not have required capability"))
		return
	}
	action := HubRequestAction{}
	if err = json.Unmarshal(body, &action); err != nil {
		ERROR(w, http.StatusUnprocessableEntity, err)
		return
	}
	results, code, err := hubRequestDispatch(r.Context(), currentHubRequestOps(), &action, jetsUser.Email)
	if err != nil {
		log.Printf("hub request action %s: %v", action.Action, err)
		ERROR(w, code, err)
		return
	}
	addToken(r, &results)
	JSON(w, http.StatusOK, results)
}

// hubRequestDispatch is the endpoint's behaviour without the http plumbing.
func hubRequestDispatch(ctx context.Context, ops hubRequestOps, a *HubRequestAction, actor string) (map[string]any, int, error) {
	if ops == nil {
		return nil, http.StatusNotFound, errors.New("this stack is not a hub (JETS_HUB_ENABLED)")
	}
	var res map[string]any
	var err error
	switch a.Action {
	case "list_spokes":
		res = ops.ListSpokes()
	case "list_requests":
		res, err = ops.ListRequests(ctx, a.Limit)
	case "propose":
		if a.StackID == "" || a.Runbook == "" {
			return nil, http.StatusBadRequest, errors.New("propose needs stack_id and runbook")
		}
		res, err = ops.Propose(ctx, actor, a.StackID, a.Runbook, a.Parameters)
	default:
		return nil, http.StatusBadRequest, errors.New("unknown hub request action " + a.Action)
	}
	if err != nil {
		return nil, control.ErrorStatus(err), err
	}
	return res, http.StatusOK, nil
}
