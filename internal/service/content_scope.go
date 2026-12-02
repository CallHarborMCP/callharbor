package service

// contentScope says whose call content a read serves and who is reading it.
// Owner reads build it with the caller as the owner. Administrator content
// access builds it with the resolved owner and the stated reason. The read code
// is the same in both cases; only the storage owner and the audit fields differ.
//
// It is unexported on purpose. The administrator path is reachable only through
// the Admin* methods, which check the role and record the access first, so no
// caller can pick another owner for an owner read.
type contentScope struct {
	actor Actor
	// ownerUserID is the user whose content is read. Storage queries use it.
	ownerUserID string
	// adminReason is the stated reason for an administrator read. It is empty
	// for an owner read.
	adminReason string
}

// ownerScope is the scope of a read the actor makes on their own call content.
func ownerScope(actor Actor) contentScope {
	return contentScope{actor: actor, ownerUserID: actor.UserID}
}

// adminScope is the scope of an administrator read of another user's content.
func adminScope(actor Actor, owner, reason string) contentScope {
	return contentScope{actor: actor, ownerUserID: owner, adminReason: reason}
}

// isAdminAccess reports whether the read is an administrator reading another
// user's content. Only then does the audit row name the administrator as the
// actor and the owner as the target with the admin role.
func (c contentScope) isAdminAccess() bool {
	return c.actor.Admin && c.ownerUserID != c.actor.UserID
}

// auditFields returns the actor role and the target user for a content read's
// audit row. An owner read keeps the existing values: role user and the actor as
// the target. An administrator read records the admin role and the owner.
func (c contentScope) auditFields() (role, target string) {
	if c.isAdminAccess() {
		return auditRoleAdmin, c.ownerUserID
	}
	return auditRoleUser, c.actor.UserID
}
