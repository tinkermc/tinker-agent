package presence

import "testing"

func TestHubRelaysAndRemovesCursorsPerServer(t *testing.T) {
	h := NewHub()
	updatesA, leaveA, initial := h.Join("survival", "user:a:tab1")
	defer leaveA()
	if len(initial) != 0 {
		t.Fatalf("initial snapshot = %v", initial)
	}
	updatesB, leaveB, _ := h.Join("survival", "user:b:tab2")
	defer leaveB()
	// A different server has a separate room.
	updatesOther, leaveOther, otherInitial := h.Join("creative", "user:a:tab1")
	defer leaveOther()
	if len(otherInitial) != 0 {
		t.Fatalf("other server initial = %v", otherInitial)
	}

	c := Cursor{Key: "user:b:tab2", ClientID: "tab2", Username: "bob", Color: "blue", ServerID: "survival", X: 0.25, Y: 0.75}
	if !h.Update(c) {
		t.Fatal("Update should accept an active watcher")
	}
	select {
	case <-updatesA:
	default:
		t.Fatal("watcher A was not notified")
	}
	select {
	case <-updatesB:
	default:
		t.Fatal("watcher B was not notified")
	}
	select {
	case <-updatesOther:
		t.Fatal("other server should not be notified")
	default:
	}

	snapA := h.Snapshot("survival", "user:a:tab1")
	if len(snapA) != 1 || snapA[0].ClientID != "tab2" || snapA[0].Username != "bob" {
		t.Fatalf("snapshot A = %+v", snapA)
	}
	if snapB := h.Snapshot("survival", "user:b:tab2"); len(snapB) != 0 {
		t.Fatalf("snapshot B should exclude self, got %+v", snapB)
	}
	if snapOther := h.Snapshot("creative", ""); len(snapOther) != 0 {
		t.Fatalf("other server snapshot = %+v", snapOther)
	}

	leaveB()
	select {
	case <-updatesA:
	default:
		t.Fatal("watcher A was not notified when B left")
	}
	if snap := h.Snapshot("survival", ""); len(snap) != 0 {
		t.Fatalf("cursor not removed on leave: %+v", snap)
	}
	if h.Update(c) {
		t.Fatal("Update should be ignored once the watcher left")
	}
}

func TestHubNotifyAllWakesWatchers(t *testing.T) {
	h := NewHub()
	updates, leave, _ := h.Join("survival", "user:a:tab1")
	defer leave()
	h.NotifyAll()
	select {
	case <-updates:
	default:
		t.Fatal("NotifyAll did not wake watcher")
	}
}
