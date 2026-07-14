package broker

type peerExpectation struct {
	verify   bool
	uid, gid int
	dev, ino uint64
}
