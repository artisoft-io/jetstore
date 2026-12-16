// Package pipelinehold is the switch that holds pipeline starts.
//
// **While the hold is on, no pipeline starts.** A request to start one is
// recorded as `pending` rather than `submitted` (InsertPipelineExecutionStatus,
// jets/datatable/pipeline_execution.go), and StartPendingTasks leaves every
// pending task where it is. Nothing fails: when the hold is released the
// pending tasks start, at the next StartPendingTasks.
//
// It exists for maintenance that takes the database away for a few minutes,
// an Aurora platform upgrade first (cdk/jetstore_one/scripts/
// upgrade_db_platform.sh): a pipeline that starts then loses its database
// mid-run.
//
// **The switch is an AWS Systems Manager parameter, not a database row**,
// because the two parties that set it cannot both reach the database: the
// upgrade script runs outside the VPC with only the aws CLI, and the
// database is the thing being restarted. The parameter is named by
// JETS_PIPELINE_HOLD_PARAMETER, one per stack (the stack appends
// JETS_STACK_SUFFIX). **The hold is on while the parameter exists**; its
// value says who set it, when and why, as JSON. The apiserver sets and
// clears it for the *Pipeline starts* dialog, the script with the aws CLI.
//
// **Unconfigured, there is no hold**: with JETS_PIPELINE_HOLD_PARAMETER unset
// (a workstation, or a stack deployed before the hold existed) every
// function here reports not held and Set refuses.
//
// **A read that fails counts as not held** (IsHeld), and is logged. The other
// choice, holding on a failed read, stops every pipeline of a deployment whose
// components cannot read the parameter (a role without the permission), which
// is a worse failure than a start during a hold someone is watching.
package pipelinehold

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

// EnvParameter is the variable naming the parameter.
const EnvParameter = "JETS_PIPELINE_HOLD_PARAMETER"

// readTimeout bounds one read of the parameter, so that a start never waits on
// Systems Manager for long.
const readTimeout = 5 * time.Second

// ErrNotConfigured is Set's and Clear's answer when no parameter is named.
var ErrNotConfigured = errors.New("pipeline hold is not configured for this deployment (JETS_PIPELINE_HOLD_PARAMETER is not set)")

// Hold is the state of the switch.
type Hold struct {
	Held   bool   `json:"held"`
	HeldBy string `json:"held_by"`
	Since  string `json:"since"`
	Reason string `json:"reason"`
}

// value is the parameter's content while the hold is on.
type value struct {
	HeldBy string `json:"held_by"`
	Since  string `json:"since"`
	Reason string `json:"reason"`
}

// store is the part of the Systems Manager client used here; a test replaces it.
type store interface {
	GetParameter(context.Context, *ssm.GetParameterInput, ...func(*ssm.Options)) (*ssm.GetParameterOutput, error)
	PutParameter(context.Context, *ssm.PutParameterInput, ...func(*ssm.Options)) (*ssm.PutParameterOutput, error)
	DeleteParameter(context.Context, *ssm.DeleteParameterInput, ...func(*ssm.Options)) (*ssm.DeleteParameterOutput, error)
}

var (
	storeMu  sync.Mutex
	theStore store
	// newStore builds the client once per process; a test replaces it.
	newStore = func(ctx context.Context) (store, error) {
		cfg, err := config.LoadDefaultConfig(ctx)
		if err != nil {
			return nil, fmt.Errorf("while loading the AWS configuration: %v", err)
		}
		return ssm.NewFromConfig(cfg), nil
	}
)

func getStore(ctx context.Context) (store, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	if theStore == nil {
		s, err := newStore(ctx)
		if err != nil {
			return nil, err
		}
		theStore = s
	}
	return theStore, nil
}

// ParameterName is the parameter's name, or "" when the hold is not configured.
func ParameterName() string {
	return os.Getenv(EnvParameter)
}

// Available reports whether this deployment has a hold.
func Available() bool {
	return ParameterName() != ""
}

// Get reads the hold. Not configured, it is not held.
func Get(ctx context.Context) (Hold, error) {
	name := ParameterName()
	if name == "" {
		return Hold{}, nil
	}
	s, err := getStore(ctx)
	if err != nil {
		return Hold{}, err
	}
	out, err := s.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name)})
	if err != nil {
		var nf *types.ParameterNotFound
		if errors.As(err, &nf) {
			return Hold{}, nil
		}
		return Hold{}, fmt.Errorf("while reading the pipeline hold %s: %v", name, err)
	}
	h := Hold{Held: true}
	if out.Parameter != nil && out.Parameter.Value != nil {
		var v value
		// A value that is not this JSON (written by hand) still holds; it
		// is then the reason.
		if json.Unmarshal([]byte(*out.Parameter.Value), &v) == nil {
			h.HeldBy, h.Since, h.Reason = v.HeldBy, v.Since, v.Reason
		} else {
			h.Reason = *out.Parameter.Value
		}
	}
	return h, nil
}

// IsHeld is Get for the start path: a failed read is logged and counts as not
// held (see the package comment).
func IsHeld(ctx context.Context) bool {
	if !Available() {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	h, err := Get(ctx)
	if err != nil {
		log.Printf("Warning: %v; pipeline starts are not held", err)
		return false
	}
	return h.Held
}

// Set turns the hold on, recording who and why; on already, it rewrites
// the record.
func Set(ctx context.Context, by, reason string) (Hold, error) {
	name := ParameterName()
	if name == "" {
		return Hold{}, ErrNotConfigured
	}
	s, err := getStore(ctx)
	if err != nil {
		return Hold{}, err
	}
	v := value{HeldBy: by, Since: time.Now().UTC().Format(time.RFC3339), Reason: reason}
	b, err := json.Marshal(v)
	if err != nil {
		return Hold{}, err
	}
	_, err = s.PutParameter(ctx, &ssm.PutParameterInput{
		Name:        aws.String(name),
		Value:       aws.String(string(b)),
		Type:        types.ParameterTypeString,
		Overwrite:   aws.Bool(true),
		Description: aws.String("JetStore pipeline hold: no pipeline starts while this parameter exists"),
	})
	if err != nil {
		return Hold{}, fmt.Errorf("while setting the pipeline hold %s: %v", name, err)
	}
	return Hold{Held: true, HeldBy: v.HeldBy, Since: v.Since, Reason: v.Reason}, nil
}

// Clear releases the hold; already off, it does nothing.
func Clear(ctx context.Context) error {
	name := ParameterName()
	if name == "" {
		return ErrNotConfigured
	}
	s, err := getStore(ctx)
	if err != nil {
		return err
	}
	_, err = s.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: aws.String(name)})
	if err != nil {
		var nf *types.ParameterNotFound
		if errors.As(err, &nf) {
			return nil
		}
		return fmt.Errorf("while clearing the pipeline hold %s: %v", name, err)
	}
	return nil
}
