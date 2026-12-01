package health

import (
	"errors"
	"fmt"
	"os"
)

func DiskCheck(dir string, minFree uint64, free func(string) (uint64, error)) func() Check {
	return func() Check {
		c := Check{Name: "disk", OK: true}
		got, err := free(dir)
		if err != nil {
			c.Detail = "free space unknown: " + err.Error()
			return c
		}
		c.Detail = fmt.Sprintf("%s free", mb(got))
		if got < minFree {
			c.OK = false
			c.Detail = fmt.Sprintf("only %s free, below the %s minimum", mb(got), mb(minFree))
		}
		return c
	}
}

func DBSizeCheck(dbPath string, maxBytes int64) func() Check {
	return func() Check {
		c := Check{Name: "database_size", OK: true}
		var total int64
		for _, p := range []string{dbPath, dbPath + "-wal"} {
			info, err := os.Stat(p)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				c.Detail = "size unknown: " + err.Error()
				return c
			}
			total += info.Size()
		}
		c.Detail = mb(uint64(total))
		if total > maxBytes {
			c.OK = false
			c.Detail = fmt.Sprintf("%s, above the %s limit", mb(uint64(total)), mb(uint64(maxBytes)))
		}
		return c
	}
}

func mb(b uint64) string {
	return fmt.Sprintf("%d MB", b>>20)
}
