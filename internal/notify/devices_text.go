package notify

import "strconv"

// The texts of a "devices wait for approval" notification (backlog
// 3.137b), shared by the e-mail and the chat presets.

// devicesTitle is the message's one line: how many devices wait, or that
// none waits any more.
func devicesTitle(ev Event) string {
	d := ev.Devices
	if ev.Kind == EventDevicesCleared || d == nil || d.Waiting == 0 {
		return "No devices wait for approval in " + ev.Org.Name + " any more"
	}
	if d.Waiting == 1 {
		return "1 device waits for approval in " + ev.Org.Name
	}
	return strconv.Itoa(d.Waiting) + " devices wait for approval in " + ev.Org.Name
}

// devicesLevel: waiting devices want someone's attention; an empty list
// is a good end.
func devicesLevel(ev Event) Level {
	if ev.Kind == EventDevicesWaiting {
		return LevelWarn
	}
	return LevelOK
}

// devicesFields lists the message's labelled values: the new devices
// since the last message, when not all of them are new.
func devicesFields(ev Event) [][2]string {
	d := ev.Devices
	if ev.Kind != EventDevicesWaiting || d == nil {
		return nil
	}
	out := [][2]string{{"Waiting", strconv.Itoa(d.Waiting)}}
	if d.New > 0 && d.New != d.Waiting {
		out = append(out, [2]string{"New", strconv.Itoa(d.New)})
	}
	return out
}
