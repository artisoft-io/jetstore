package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/artisoft-io/jetstore/jets/compilerv2/analyzer"
	"github.com/artisoft-io/jetstore/jets/compilerv2/compiler"
	"github.com/artisoft-io/jetstore/jets/jetrules/rete"
	"github.com/artisoft-io/jetstore/jets/run_reports/tarextract"
	"github.com/artisoft-io/jetstore/jets/utils"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Workspace compilation function v2

func compileWorkspaceV2(dbpool *pgxpool.Pool, workspaceControl *rete.WorkspaceControl, version string, opts ...CompileOption) (string, error) {

	var options compileOptions
	for _, opt := range opts {
		opt(&options)
	}

	var jrCompiler *compiler.Compiler
	var err error
	var buf strings.Builder
	workspaceName := workspaceControl.WorkspaceName

	// Make the build directory if not exists
	buildDir := fmt.Sprintf("%s/%s/build", workspaceHome, workspaceName)
	err = utils.EnsureWorkspaceDir(buildDir)
	if err != nil {
		return "", fmt.Errorf("while creating build directory: %v", err)
	}

	// Remove existing workspace.db if exists
	err = os.Remove(fmt.Sprintf("%s/%s/workspace.db", workspaceHome, workspaceName))
	if err != nil {
		log.Printf("failed to remove existing workspace.db: %v", err)
	}

	// Compile the workspace locally
	var fullModel *rete.JetruleModel
	fmt.Fprintf(&buf, "(Compiler V2) Compiling workspace %s at version %s\n", workspaceName, version)

	// b,_ := json.Marshal(workspaceControl)
	// fmt.Fprintf(&buf, "Workspace control:\n%s\n", string(b))

	// For  each main rule files in workspace control, create a compiler instance
	// and compile the rule file
	// Collect the set of main rule files
	mainRuleFiles := make(map[string]bool)
	for i := range workspaceControl.RuleSets {
		mainRuleFiles[workspaceControl.RuleSets[i]] = true
	}
	// Verify the integrity of workspace_control.json:
	// Make sure all rule sets in rule sequences exist in rule sets
	for i := range workspaceControl.RuleSequences {
		for j := range workspaceControl.RuleSequences[i].RuleSets {
			if _, ok := mainRuleFiles[workspaceControl.RuleSequences[i].RuleSets[j]]; !ok {
				return "", fmt.Errorf("rule set '%s' in rule sequence '%s' not found in workspace control rule sets",
					workspaceControl.RuleSequences[i].RuleSets[j], workspaceControl.RuleSequences[i].Name)
			}
		}
	}
	// Keep reference to all classes, tables, and lookup tables
	var classes []*rete.ClassNode
	var tables []*rete.TableNode
	var lookupTables []*rete.LookupTableNode

	// Compile in a fixed order. Ranging over mainRuleFiles put the main files in
	// map order, which Go randomises, so two compiles of the same workspace
	// assigned workspace.db keys differently and merged the workspace-wide class
	// view differently. Neither is a correctness bug on its own, but a build
	// whose output cannot be compared with the previous one is a build whose
	// output cannot be reviewed.
	orderedRuleFiles := make([]string, 0, len(mainRuleFiles))
	for name := range mainRuleFiles {
		orderedRuleFiles = append(orderedRuleFiles, name)
	}
	sort.Strings(orderedRuleFiles)

	workspacePath := fmt.Sprintf("%s/%s", workspaceHome, workspaceName)
	for _, name := range orderedRuleFiles {
		// name is the file path relative to workspace home
		fmt.Fprintf(&buf, "Compiling rule file: %s\n", name)
		jrCompiler = compiler.NewCompiler(
			workspacePath, name, false, workspaceControl.UseTraceMode,
			workspaceControl.AutoAddResources)
		err = jrCompiler.Compile()
		if err != nil {
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			buf.WriteString(jrCompiler.ParseLog().String())
			buf.WriteString(jrCompiler.ErrorLog().String())
			buf.WriteString(fmt.Sprintf("while compiling rule file '%s': %v", name, err))
			cmdLog := buf.String()
			log.Println(cmdLog)
			log.Printf("Error while compiling rule file '%s': %v", name, err)
			log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
			return cmdLog, fmt.Errorf("while compiling rule file '%s': %v", name, err)
		}
		buf.WriteString(jrCompiler.ParseLog().String())
		// A compile that succeeded may still have warned. The warnings are in
		// the error log, which only a failed compile wrote here; the ones the
		// compiler also writes to the parse log (an identifier created as a
		// resource) were shown, and the rest -- the aggregate and salience
		// warnings -- reached the process log only, until 2026-10-12.
		buf.WriteString(compileWarnings(jrCompiler.ErrorLog().String(), jrCompiler.ParseLog().String()))
		// Perform predicate dependency
		analyzer := analyzer.NewAnalyzer(workspacePath, name, "predicates", "", true, jrCompiler)
		err = analyzer.Analyze()
		if err != nil {
			log.Println("** ERROR during analysis:")
			return buf.String(), fmt.Errorf("while analyzing rule file '%s': %v", name, err)
		}
		log.Println("** Analysis successful")

		// Save the compiler model
		err = jrCompiler.SaveModel()
		if err != nil {
			log.Println("** ERROR saving model:", err.Error())
			return buf.String(), fmt.Errorf("while saving model: %w", err)
		}

		// Collect the classes, tables, and lookup tables
		classes = append(classes, jrCompiler.JetRuleModel().Classes...)
		tables = append(tables, jrCompiler.JetRuleModel().Tables...)
		lookupTables = append(lookupTables, jrCompiler.JetRuleModel().LookupTables...)
		// And the exceptions its rules raise, for the error code catalogue's check
		if options.raises != nil {
			addRaises(options.raises, ExceptionRaises(jrCompiler.JetRuleModel()))
		}

		// Split the compiled model into '.rete.json',  '.model.json' and  '.triples.json '
		// into the build directory

		// Save the rete network in .rete.json
		fullModel = jrCompiler.JetRuleModel()
		reteModel := &rete.JetruleModel{
			MainRuleFileName: fullModel.MainRuleFileName,
			Resources:        fullModel.Resources,
			LookupTables:     fullModel.LookupTables,
			ReteNodes:        fullModel.ReteNodes,
		}
		// Save the rete network to build directory
		// name is the file path relative to workspace home
		fpath := fmt.Sprintf("%s/%s/build/%s.rete.json", workspaceHome,
			wprefix, strings.TrimSuffix(name, ".jr"))
		// Make sure the directory exists
		err = utils.EnsureWorkspaceDir(filepath.Dir(fpath))
		if err != nil {
			return "", fmt.Errorf("while creating build sub-directory: %v", err)
		}
		// log.Println("Writing JetStore Rete Network of", name, "to:", fpath)
		file, err := os.OpenFile(fpath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			err = fmt.Errorf("while opening .rete.json for write (compile_workspace_v2):%v", err)
			return err.Error(), err
		}
		encoder := json.NewEncoder(file)
		encoder.Encode(reteModel)
		file.Close()

		// Save classes and tables in .model.json
		clsTblModel := &rete.JetruleModel{
			MainRuleFileName: fullModel.MainRuleFileName,
			Classes:          fullModel.Classes,
			Tables:           fullModel.Tables,
		}
		// Save in the build directory
		fpath = fmt.Sprintf("%s/%s/build/%s.model.json", workspaceHome,
			wprefix, strings.TrimSuffix(name, ".jr"))
		log.Println("Writing JetStore Classes and Tables Model of", name, "to:", fpath)
		file, err = os.OpenFile(fpath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			err = fmt.Errorf("while opening .model.json for write (compile_workspace_v2):%v", err)
			return err.Error(), err
		}
		encoder = json.NewEncoder(file)
		encoder.Encode(clsTblModel)
		file.Close()

		// Save rule config in .config.json
		ruleConfig := &rete.JetruleModel{
			MainRuleFileName: fullModel.MainRuleFileName,
			JetstoreConfig:   fullModel.JetstoreConfig,
		}
		// Save in the build directory
		fpath = fmt.Sprintf("%s/%s/build/%s.config.json", workspaceHome,
			wprefix, strings.TrimSuffix(name, ".jr"))
		log.Println("Writing JetStore rule config of", name, "to:", fpath)
		file, err = os.OpenFile(fpath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			err = fmt.Errorf("while opening .config.json for write (compile_workspace_v2):%v", err)
			return err.Error(), err
		}
		encoder = json.NewEncoder(file)
		encoder.Encode(ruleConfig)
		file.Close()

		// Save triples in .triples.json
		tripleModel := &rete.JetruleModel{
			MainRuleFileName: fullModel.MainRuleFileName,
			Triples:          fullModel.Triples,
		}
		// Save in the build directory
		fpath = fmt.Sprintf("%s/%s/build/%s.triples.json", workspaceHome,
			wprefix, strings.TrimSuffix(name, ".jr"))
		// log.Println("Writing JetStore Triples Model of", name, "to:", fpath)
		file, err = os.OpenFile(fpath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			err = fmt.Errorf("while opening .triples.json for write (compile_workspace_v2):%v", err)
			return err.Error(), err
		}
		encoder = json.NewEncoder(file)
		encoder.Encode(tripleModel)
		file.Close()
	}

	// Add all rule sequences
	buf.WriteString("Add rule sequences to workspace.db\n")
	wdb, err := compiler.NewWorkspaceDB(context.TODO(), workspacePath)
	if err != nil {
		return buf.String(), fmt.Errorf("while creating workspace.db: %w", err)
	}
	wcPath := fmt.Sprintf("%s/workspace_control.json", workspacePath)
	workspaceControl, err = rete.LoadWorkspaceControl(wcPath)
	if err != nil {
		return buf.String(), fmt.Errorf("while loading workspace control: %w", err)
	}
	err = wdb.SaveRuleSequences(context.TODO(), wdb.DB, workspaceControl)
	if err != nil {
		return buf.String(), fmt.Errorf("failed to save rule sequences: %w", err)
	}

	// Record the rules unit tests. A test file
	// that fails validation is recorded with its findings rather than failing
	// the compile: a broken test must not stop a workspace deploying.
	recorded, invalid, err := SaveUnitTests(context.TODO(), wdb.DB, workspacePath)
	if err != nil {
		return buf.String(), fmt.Errorf("failed to save rules unit tests: %w", err)
	}
	fmt.Fprintf(&buf, "Recorded %d rules unit tests in workspace.db, %d of them invalid\n", recorded, invalid)

	// All files are now compiled
	// The rebuild is skipped when the existing lookup.db was built from the same
	// inputs (lookup_db_fingerprint.go); the log says which happened and why.
	buf.WriteString("All main rule files compiled, now package the lookup.db file\n")
	lookupDbResult, err := EnsureLookupDb(lookupTables)
	if err != nil {
		log.Println("Error packaging lookup tables to SQLite:", err)
		return buf.String(), err
	}
	buf.WriteString(lookupDbResult.String())

	// The reference tables are not in lookup.db: the image build packages them
	// into the reference database (reference_db.go), and every other compile
	// only says so.
	referenceDbResult, err := ensureReferenceDb(lookupTables,
		fmt.Sprintf("%s/%s", workspaceHome, workspaceName), options.referenceDbPath)
	if err != nil {
		log.Println("Error building the reference database:", err)
		return buf.String(), err
	}
	buf.WriteString(referenceDbResult.String())
	// The image build's list of the files only the reference database reads,
	// which the compute-pipes images leave out (WriteReferenceSources).
	if options.referenceSourcesPath != "" {
		sources := referenceSources(lookupTables, fmt.Sprintf("%s/%s", workspaceHome, workspaceName), referenceDbResult)
		if err := writeReferenceSources(options.referenceSourcesPath, sources); err != nil {
			return buf.String(), err
		}
	}

	// Archive reports: an empty archive when the workspace has no reports/
	// (reportsArchivePaths).
	inputPath := reportsArchivePaths(workspaceHome, workspaceName)
	outputPath := fmt.Sprintf("%s/%s/reports.tgz", workspaceHome, workspaceName)
	err = tarextract.CreateTarGz(fmt.Sprintf("%s/%s", workspaceHome, workspaceName), inputPath, outputPath)
	buf.WriteString("\nArchiving the reports\n")
	if err != nil {
		buf.WriteString(fmt.Sprintf("While creating reports.tgz: %v\n", err))
		log.Println(err)
		return buf.String(), err
	}
	if len(inputPath) == 0 {
		buf.WriteString("The workspace has no reports/ directory, so reports.tgz is empty\n")
	} else {
		buf.WriteString("Workspace reports archived in reports.tgz\n")
	}

	// Save the workspace-wide classes and tables in the workspace build directory
	// Create a map to save them in a lookup-like structure.
	// A class imported by more than one main rule file is compiled once per main
	// file, and each of those nodes only knows what its own compilation unit saw -
	// in particular SubClasses, which is derived from the classes declared in that
	// unit. Keeping the last node visited would therefore give the workspace-wide
	// view one main file's answer, chosen by map iteration order. Merge instead.
	domainClasses := make(map[string]*rete.ClassNode)
	domainTables := make(map[string]*rete.TableNode)
	domainProperties := make(map[string]*rete.PropertyNode)
	for _, cls := range classes {
		if existing, ok := domainClasses[cls.Name]; ok {
			mergeClassNode(existing, cls)
		} else {
			domainClasses[cls.Name] = cloneClassNode(cls)
		}
		for i := range cls.DataProperties {
			prop := cls.DataProperties[i]
			domainProperties[prop.Name] = &prop
		}
	}
	for _, tbl := range tables {
		domainTables[tbl.TableName] = tbl
	}
	// Save the indexed list of classes, properties and tables to the root of build directory
	fpath := fmt.Sprintf("%s/%s/build/classes.json", workspaceHome, wprefix)
	// log.Println("Writing JetStore Classes to:", fpath)
	file, err := os.OpenFile(fpath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		err = fmt.Errorf("while opening classes.json for write (compile_workspace):%v", err)
		return err.Error(), err
	}
	encoder := json.NewEncoder(file)
	encoder.Encode(domainClasses)
	file.Close()

	// Properties
	fpath = fmt.Sprintf("%s/%s/build/properties.json", workspaceHome, wprefix)
	// log.Println("Writing JetStore Properties to:", fpath)
	file, err = os.OpenFile(fpath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		err = fmt.Errorf("while opening properties.json for write (compile_workspace):%v", err)
		return err.Error(), err
	}
	encoder = json.NewEncoder(file)
	encoder.Encode(domainProperties)
	file.Close()

	// Tables
	fpath = fmt.Sprintf("%s/%s/build/tables.json", workspaceHome, wprefix)
	// log.Println("Writing JetStore Tables to:", fpath)
	file, err = os.OpenFile(fpath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		err = fmt.Errorf("while opening tables.json for write (compile_workspace):%v", err)
		return err.Error(), err
	}
	encoder = json.NewEncoder(file)
	encoder.Encode(domainTables)
	file.Close()

	// Archive the build rules and cpipes config
	inputPath = workspaceArchivePaths(workspaceHome, workspaceName)
	outputPath = fmt.Sprintf("%s/%s/workspace.tgz", workspaceHome, workspaceName)
	buf.WriteString("\nArchiving the build and cpipes config directories\n")
	err = tarextract.CreateTarGz(fmt.Sprintf("%s/%s", workspaceHome, workspaceName), inputPath, outputPath)
	if err != nil {
		buf.WriteString("Error:")
		buf.WriteString(err.Error())
	}
	cmdLog := buf.String()
	if err != nil {
		log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
		log.Println(cmdLog)
		log.Println("=*=*=*=*=*=*=*=*=*=*=*=*=*=*")
		return cmdLog, fmt.Errorf("while archiving the jet_rules folder : %v", err)
	}

	log.Println("COMPILE WORKSPACE CAPTURED OUTPUT:")
	log.Println("============================")
	log.Println(cmdLog)
	log.Println("============================")

	if dbpool == nil {
		return buf.String(), nil
	}
	if devMode {
		log.Println("IN DEV MODE = Skipping copy large object to DB")
	} else {
		buf.WriteString("\nCopy the sqlite file to db\n")
		err = UploadWorkspaceAssets(dbpool, workspaceName, version)
	}
	if err == nil {
		err = UpdateWorkspaceVersionDb(dbpool, workspaceName, version)
	}
	if err != nil {
		buf.WriteString("Failed to update worspace version to db:")
		buf.WriteString(err.Error())
		buf.WriteString("\n")
	}

	return buf.String(), err
}

// compileWarnings returns the warning lines of a rule file's error log that
// its parse log does not already carry, under a heading, or "" when there are
// none. The compiler marks a warning by the text "warning:" (compilerv2's
// severityOf); anything else in the error log is an error and fails the compile
// before this is reached.
func compileWarnings(errorLog, parseLog string) string {
	shown := make(map[string]bool)
	for _, line := range strings.Split(parseLog, "\n") {
		shown[strings.TrimSpace(line)] = true
	}
	var b strings.Builder
	for _, line := range strings.Split(errorLog, "\n") {
		if strings.TrimSpace(line) == "" || !strings.Contains(line, "warning:") || shown[strings.TrimSpace(line)] {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Compilation warnings:\n")
		}
		b.WriteString("  ")
		b.WriteString(strings.TrimSpace(line))
		b.WriteString("\n")
	}
	return b.String()
}
