package model

type MessageHeader struct {
	Key   string
	Value []byte
}

type Message struct {
	Topic     string
	Key       []byte
	Value     []byte
	Headers   []MessageHeader
	Partition int32
	Offset    int64
}
