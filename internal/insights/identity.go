package insights

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"time"
)

// visitIdle ends a visit after this many idle seconds.
const visitIdle = 30 * 60

// sessionID is the visitor id: a hash of the month's salt, the unpadded
// `{year}-{month}` of now, the internal source id, the address, and the user
// agent. The address itself is never stored.
func sessionID(salt, sourceID, ip, userAgent string, now int64) string {
	at := time.Unix(now, 0).UTC()
	hash := sha256.New()
	hash.Write([]byte(salt))
	hash.Write([]byte(strconv.Itoa(at.Year()) + "-" + strconv.Itoa(int(at.Month()))))
	hash.Write([]byte(sourceID))
	hash.Write([]byte(ip))
	hash.Write([]byte(userAgent))
	return hex.EncodeToString(hash.Sum(nil)[:16])
}

func visitID(sessionID string, startedAt int64) string {
	hash := sha256.New()
	hash.Write([]byte(sessionID))
	hash.Write(binary.LittleEndian.AppendUint64(nil, uint64(startedAt)))
	return hex.EncodeToString(hash.Sum(nil)[:16])
}

// day is the UTC midnight of a unix timestamp.
func day(timestamp int64) int64 {
	return timestamp - ((timestamp%86_400)+86_400)%86_400
}

func nowSecs() int64 { return time.Now().Unix() }
