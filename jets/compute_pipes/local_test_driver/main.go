package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/artisoft-io/jetstore/jets/awsi"
	"github.com/artisoft-io/jetstore/jets/compute_pipes"
	"github.com/artisoft-io/jetstore/jets/compute_pipes/jetrules_native_adaptor"
	"github.com/artisoft-io/jetstore/jets/workspace"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Booter utility to execute cpipes (loader) in loop for each jets_partition
// Command line arguments compatible with loader/server (cpipes)

// Env variables:
// JETS_BUCKET
// JETS_DSN_SECRET (needed only without JETS_DSN_URI_VALUE)
// JETS_DSN_URI_VALUE the connection string, in place of the secret
// JETS_REGION
// JETS_s3_INPUT_PREFIX
// JETS_s3_OUTPUT_PREFIX
// JETS_s3_STAGE_PREFIX
// JETS_s3_SCHEMA_TRIGGERS
// JETS_S3_KMS_KEY_ARN
// USING_SSH_TUNNEL Connect  to DB using ssh tunnel (expecting the ssh open)
//
// Rules run on the C++ engine, the only one (the Go engine was retired in October
// 2026), so DEPLOY_CPIPES_NATIVE, which chose between them, is no longer read.
//
// A use_python_node step runs on a Python cp_node served over HTTP; pass its
// URL with -python_node_url. Go nodes run in this process, or on the native
// node image with -go_node_url. README.md has the docker run commands.
var pipelineExecKey = flag.Int("pipeline_execution_key", -1, "Pipeline execution key (required)")
var fileKey = flag.String("file_key", "", "the input file_key (required)")
var sessionId = flag.String("session_id", "", "Pipeline session ID (required)")

var awsDsnSecret string
var dbPoolSize int
var usingSshTunnel bool
var awsRegion string
var awsBucket string
var dsn string
var dbpool *pgxpool.Pool

// var nbrNodes int

type JetRulesProxyImpl struct {
}

func (j *JetRulesProxyImpl) GetNativeFactory() compute_pipes.JetRulesFactory {
	return jetrules_native_adaptor.NewJetRulesFactory()
}

func main() {
	// utils.UseJetStoreLogger()
	log.Println("LOCAL TEST DRIVER CMD LINE ARGS:", os.Args[1:])
	flag.Parse()
	start := time.Now()
	defer func() {
		log.Printf("*** COMPLETED in %v ***", time.Since(start))
	}()
	hasErr := false
	var errMsg []string
	var err error
	dbPoolSize = 10
	awsDsnSecret = os.Getenv("JETS_DSN_SECRET")
	awsRegion = os.Getenv("JETS_REGION")
	if awsRegion == "" {
		hasErr = true
		errMsg = append(errMsg, "aws region must be provided using env JETS_REGION")
	}
	awsBucket = os.Getenv("JETS_BUCKET")
	if awsBucket == "" {
		hasErr = true
		errMsg = append(errMsg, "Bucket must be provided using env var JETS_BUCKET")
	}
	if os.Getenv("JETS_s3_INPUT_PREFIX") == "" {
		hasErr = true
		errMsg = append(errMsg, "env var JETS_s3_INPUT_PREFIX must be provided")
	}
	if os.Getenv("JETS_s3_OUTPUT_PREFIX") == "" {
		hasErr = true
		errMsg = append(errMsg, "env var JETS_s3_OUTPUT_PREFIX must be provided")
	}
	_, usingSshTunnel = os.LookupEnv("USING_SSH_TUNNEL")
	if !usingSshTunnel {
		hasErr = true
		errMsg = append(errMsg, "env USING_SSH_TUNNEL must be set for local testing")
	} else {
		log.Println("Using SSH Tunnel to connect to DB")
	}

	dsn, err = resolveDsn(os.Getenv("JETS_DSN_URI_VALUE"), awsDsnSecret, func(secret string) (string, error) {
		return awsi.GetDsnFromSecret(secret, usingSshTunnel, dbPoolSize)
	})
	if err != nil {
		log.Println(err)
		hasErr = true
		errMsg = append(errMsg, err.Error())
	}

	log.Println("CP Starter:")
	log.Println("-----------")
	log.Println("Got argument: awsBucket", awsBucket)
	log.Println("Got argument: awsDsnSecret len", len(awsDsnSecret))
	log.Println("Got env: JETS_DSN_URI_VALUE len", len(os.Getenv("JETS_DSN_URI_VALUE")))
	log.Println("Got argument: dbPoolSize", dbPoolSize)
	log.Println("Got argument: awsRegion", awsRegion)
	log.Println("Got env: JETS_S3_KMS_KEY_ARN", os.Getenv("JETS_S3_KMS_KEY_ARN"))

	if hasErr {
		for _, msg := range errMsg {
			log.Println("** error:", msg)
		}
		log.Panic("Invalid argument(s)")
	}

	// open db connection
	dbpool, err = pgxpool.New(context.Background(), dsn)
	if err != nil {
		log.Fatalf("while opening db connection: %v", err)
	}
	defer dbpool.Close()

	// Sync workspace files
	// Fetch the jetrules and lookup db
	// When in dev mode, the apiserver refreshes the overriten workspace files
	_, devMode := os.LookupEnv("JETSTORE_DEV_MODE")
	if !devMode {
		// Get the compiled rules
		_, err = workspace.SyncWorkspaceFiles(dbpool, os.Getenv("WORKSPACE"), "workspace.tgz", true, false)
		if err != nil {
			log.Panicf("Error while synching workspace file from db: %v", err)
		}
		// Get the compiled lookups
		_, err = workspace.SyncWorkspaceFiles(dbpool, os.Getenv("WORKSPACE"), "sqlite", false, true)
		if err != nil {
			log.Panicf("Error while synching workspace file from db: %v", err)
		}
	} else {
		log.Println("We are in DEV_MODE, do not sync workspace file from db")
	}
	var b []byte

	jrProxy := &JetRulesProxyImpl{}

	// Start Sharding
	shardingArgs := &compute_pipes.StartComputePipesArgs{
		PipelineExecKey: *pipelineExecKey,
		FileKey:         *fileKey,
		SessionId:       *sessionId,
	}
	ctx := context.Background()
	fmt.Println("Start Sharding Arguments")
	b, _ = json.MarshalIndent(shardingArgs, "", " ")
	fmt.Println(string(b))
	cpShardingRun, _, err := shardingArgs.StartShardingComputePipes(ctx, dbpool)
	if err != nil {
		log.Fatalf("while calling StartShardingComputePipes: %v", err)
	}
	// fmt.Println("Sharding Map Arguments")
	// b, _ = json.MarshalIndent(cpShardingRun, "", " ")
	// fmt.Println(string(b))

	// Perform Sharding
	var iter int
	var cpRun *compute_pipes.ComputePipesRun
	cpipesCommands := cpShardingRun.CpipesCommands.([]compute_pipes.ComputePipesNodeArgs)
	for i := range cpipesCommands {
		cpipesCommand := cpipesCommands[i]
		err = runNode(ctx, "Sharding", i, false, cpipesCommand, jrProxy)
		if err != nil {
			log.Fatalf("while sharding node %d: %v", i, err)
		}
	}
	if cpShardingRun.IsLastReducing {
		goto completed
	}

	// Start Reducing
	iter = 1
	cpRun = &cpShardingRun
	for {
		fmt.Println("*** REDUCING ITER", iter, "Calling StartReducingComputePipes")
		iter += 1
		cpReducingRun, err := cpRun.StartReducing.StartReducingComputePipes(ctx, dbpool)
		done, err := reducingStartDone(cpReducingRun, err)
		switch {
		case err != nil:
			log.Fatalf("while calling StartReducingComputePipes: %v", err)
		case done:
			goto completed
		default:
			// fmt.Println("Reducing Map Arguments")
			// b, _ = json.MarshalIndent(cpReducingRun, "", " ")
			// fmt.Println(string(b))

			// Perform Reducing
			cpipesCommands = cpReducingRun.CpipesCommands.([]compute_pipes.ComputePipesNodeArgs)
			// The state machine's choice, made the same way: the reducing starter
			// sets UsePythonReducingTask from the step's use_python_node, and the
			// Python arm is taken on it. Refused rather than run on the Go node,
			// which would fail later on an operator it does not have.
			if _, err := nodeTarget(cpReducingRun.UsePythonReducingTask, *pythonNodeURL, *goNodeURL); err != nil {
				log.Fatalf("reducing iteration %d: %v", iter-1, err)
			}
			for i := range cpipesCommands {
				cpipesCommand := cpipesCommands[i]
				err = runNode(ctx, "Reducing", i, cpReducingRun.UsePythonReducingTask, cpipesCommand, jrProxy)
				if err != nil {
					log.Fatalf("while reducing node %d: %v", i, err)
				}
			}
			if cpReducingRun.IsLastReducing {
				goto completed
			}
			cpRun = &cpReducingRun
		}
	}
completed:
	log.Println("That's it folks!")
}

// resolveDsn is the database connection string: JETS_DSN_URI_VALUE when it is
// given, as update_db and run_reports take it, else the one in the secret
// JETS_DSN_SECRET names, which is read only then.
func resolveDsn(uri, secret string, fromSecret func(secret string) (string, error)) (string, error) {
	switch {
	case uri != "":
		return uri, nil
	case secret == "":
		return "", fmt.Errorf("the database connection must be provided using env JETS_DSN_URI_VALUE or JETS_DSN_SECRET")
	}
	dsn, err := fromSecret(secret)
	if err != nil {
		return "", fmt.Errorf("while getting dsn from aws secret: %v", err)
	}
	return dsn, nil
}

// reducingStartDone is the reducing loop's reading of what
// StartReducingComputePipes returned: an error, which ends the run as failed,
// and otherwise whether the run has no step left to start (NoMoreTask), which
// ends it as completed.
func reducingStartDone(run compute_pipes.ComputePipesRun, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	return run.NoMoreTask, nil
}

// runNode runs one node where nodeTarget says: in this process, or on an
// emulated node Lambda.
func runNode(ctx context.Context, stage string, i int, usePython bool,
	cmd compute_pipes.ComputePipesNodeArgs, jrProxy *JetRulesProxyImpl) error {
	target, err := nodeTarget(usePython, *pythonNodeURL, *goNodeURL)
	if err != nil {
		return err
	}
	if target != "" {
		fmt.Println("##", stage, "Node", i, "Calling the node at", target)
		return invokeLambdaNode(ctx, target, cmd)
	}
	fmt.Println("##", stage, "Node", i, "Calling CoordinateComputePipes")
	return (&cmd).CoordinateComputePipes(ctx, dbpool, jrProxy)
}
