package compute_pipes

import "sync"

// What a worker records about the operators its `when` passed over, so that a
// table written by none of them can say so rather than read as an empty load.
//
// A transformation whose when is false gets no evaluator
// (BuildPipeTransformationEvaluator), its output channel is closed with nothing
// sent on it, and the table writer draining that channel copies no row. Its
// result is then indistinguishable from a load that ran and matched nothing:
// one sink, a row count of 0. The run manifest read it as written. So the
// builder records, per channel, how many of the operators writing it were
// passed over by their when and how many were built, and a table writer that
// copied no row and whose channel was written only by passed-over operators
// reports WhenFalse.
//
// Only operators built by BuildPipeTransformationEvaluator are counted. A
// channel with another writer, such as the sink the default error channels fan
// into (startDefaultErrorChannelFanIn), has no count and never reports
// WhenFalse.

// whenProducers counts, per channel name, the operators of this worker that
// were to write it: passed over by their when, or built.
type whenProducers struct {
	mu      sync.Mutex
	skipped map[string]int
	built   map[string]int
}

// recordProducer counts one operator writing each of the channels named, as
// built or as passed over by its when. Empty names are ignored.
func (r *ChannelRegistry) recordProducer(names []string, built bool) {
	if r == nil {
		return
	}
	p := &r.whenProducers
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.skipped == nil {
		p.skipped = make(map[string]int)
		p.built = make(map[string]int)
	}
	for _, name := range names {
		if len(name) == 0 {
			continue
		}
		if built {
			p.built[name]++
		} else {
			p.skipped[name]++
		}
	}
}

// writtenOnlyByWhenFalse says whether at least one operator was to write the
// channel and every one of them was passed over by its when.
func (r *ChannelRegistry) writtenOnlyByWhenFalse(name string) bool {
	if r == nil {
		return false
	}
	p := &r.whenProducers
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.skipped[name] > 0 && p.built[name] == 0
}

// transformationOutputChannels are the names of the channels an operator
// writes: its output_channel, its error channel, and the further outputs of
// the operators that have them, as the executors close them
// (StartFanOutPipe).
func transformationOutputChannels(spec *TransformationSpec) []string {
	if spec == nil {
		return nil
	}
	names := []string{spec.OutputChannel.Name}
	if ec := errorChannelConfig(spec); ec != nil {
		names = append(names, ec.Name)
	}
	if spec.JetrulesConfig != nil {
		for i := range spec.JetrulesConfig.OutputChannels {
			names = append(names, spec.JetrulesConfig.OutputChannels[i].Name)
		}
	}
	if spec.AnonymizeConfig != nil && spec.AnonymizeConfig.KeysOutputChannel != nil {
		names = append(names, spec.AnonymizeConfig.KeysOutputChannel.Name)
	}
	if spec.ClusteringConfig != nil && spec.ClusteringConfig.CorrelationOutputChannel != nil {
		names = append(names, spec.ClusteringConfig.CorrelationOutputChannel.Name)
	}
	for _, c := range siteOutputChannelConfigs(spec) {
		names = append(names, c.Name)
	}
	return names
}
