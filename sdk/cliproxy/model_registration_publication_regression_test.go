package cliproxy

type registrationInterleaveRuntime struct{ onRead func() }

func (r *registrationInterleaveRuntime) GetClientID() string { r.onRead(); return "" }
