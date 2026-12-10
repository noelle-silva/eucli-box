package engine

import (
	"encoding/binary"
	"hash/fnv"
	"math/rand/v2"
)

// NewTopicRNG 由种子、批次序号与主题名确定性派生伪随机源。
// 派生过程不读取系统时钟，也不依赖全局随机状态：
// 相同三元组在任何进程、任何机器上都得到相同序列。
func NewTopicRNG(seed int64, batchIndex int, topicName string) *rand.Rand {
	hash := fnv.New64a()
	var buffer [8]byte
	binary.LittleEndian.PutUint64(buffer[:], uint64(seed))
	_, _ = hash.Write(buffer[:])
	binary.LittleEndian.PutUint64(buffer[:], uint64(batchIndex))
	_, _ = hash.Write(buffer[:])
	_, _ = hash.Write([]byte(topicName))
	stream := hash.Sum64()
	return rand.New(rand.NewPCG(uint64(seed)^0x9e3779b97f4a7c15, stream))
}
