package buf

// Generate VoIP Location API ; the VoIP PUSH (incoming calls) contract
//go:generate buf generate ../../protos/im --template buf.gen.voip.yaml --path ../../protos/im/service/voip/v1/service_location.proto --path ../../protos/im/service/voip/v1/peer.proto
