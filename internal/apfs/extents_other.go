//go:build !darwin

package apfs

import "os"

func QueryExtents(_ *os.File) (*ExtentMap, error) {
	return nil, nil
}
func QueryLogicalExtents(_ *os.File)(*ExtentMap,error){return nil,nil}
