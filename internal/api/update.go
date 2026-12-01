package api

// The update entity shows Home Assistant the installed and the latest btproxy version. The proxy cannot install
// a release: Home Assistant shows an Install button on every device's update entity all the same, and pressing it
// only logs how to upgrade.

// UpdateSource knows the latest release.
type UpdateSource interface {
	// Current is the version running.
	Current() string
	// Latest is the latest release; ok is false until it is known.
	Latest() (version, url, notes string, ok bool)
	// Check looks for a new release soon, without waiting for it.
	Check()
	// Install is Home Assistant's Install button. The proxy cannot install, so it only logs how to.
	Install()
}

const (
	updateID      = "firmware"
	updateCheck   = 2 // UpdateCommand UPDATE_COMMAND_CHECK
	updateInstall = 1 // UPDATE_COMMAND_UPDATE
)

type updateEntity struct {
	entityHeader
	src UpdateSource
}

// info encodes ListEntitiesUpdateResponse.
func (e *updateEntity) info() (uint32, []byte) {
	var m enc
	m.str(1, e.id)
	m.fixed32(2, e.key())
	m.str(3, e.name)
	m.uint(7, entityConfig)
	m.str(8, "firmware")
	return msgListEntitiesUpdateResponse, m.b
}

// state encodes UpdateStateResponse; missing_state until the latest release is known.
func (e *updateEntity) state() (uint32, []byte, bool) {
	latest, url, notes, ok := e.src.Latest()
	var m enc
	m.fixed32(1, e.key())
	m.bool(2, !ok)
	m.str(6, e.src.Current())
	if ok {
		m.str(7, latest)
		m.str(8, "btproxy")
		m.str(9, notes)
		m.str(10, url)
	}
	return msgUpdateStateResponse, m.b, true
}

// PushStates sends every entity's state to the clients subscribed to states, for a source whose state changed.
func (s *Server) PushStates() { s.pushStates() }

// updateCommand handles UpdateCommandRequest; an unknown key or command is ignored.
func (c *client) updateCommand(f Frame) bool {
	fs, err := fields(f.Payload)
	if err != nil {
		return c.bad(f.Type, err)
	}
	var key uint32
	var cmd uint64
	for _, x := range fs {
		switch x.num {
		case 1:
			key = uint32(x.v)
		case 2:
			cmd = x.v
		}
	}
	src := c.s.cfg.Update
	if src == nil || key != entityKey(updateID) {
		c.log.Debug("command for an unknown update entity", "key", key)
		return true
	}
	switch cmd {
	case updateCheck:
		src.Check()
	case updateInstall:
		src.Install()
	default:
		c.log.Debug("unknown update command", "command", cmd)
	}
	return true
}
