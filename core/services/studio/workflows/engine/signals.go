package engine

import "encoding/json"

// readSignals reads the signals sent to the run since the last pass.
func (st *runState) readSignals() error {
	id := st.run.ID
	evs, err := st.e.o.Store.Events(st.ctx, id, st.t.sigAfter[id], 0)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		st.t.sigAfter[id] = ev.Seq
		if ev.Type != EventSignal && ev.Type != EventSignalUsed {
			continue
		}
		var d EventData
		if json.Unmarshal(ev.Data, &d) != nil {
			continue
		}
		if ev.Type == EventSignalUsed {
			list := st.t.signals[id]
			for i, s := range list {
				if s.seq == d.Seq {
					st.t.signals[id] = append(list[:i:i], list[i+1:]...)
					break
				}
			}
			continue
		}
		if d.Signal == nil || d.Item == nil {
			continue
		}
		st.t.signals[id] = append(st.t.signals[id], pendingSignal{seq: ev.Seq, step: ev.StepID, item: *d.Item, sig: *d.Signal})
	}
	return nil
}

func (st *runState) takeSignal(step string, item int) (pendingSignal, bool) {
	list := st.t.signals[st.run.ID]
	for i, s := range list {
		if s.step == step && s.item == item {
			st.t.signals[st.run.ID] = append(list[:i:i], list[i+1:]...)
			return s, true
		}
	}
	return pendingSignal{}, false
}
