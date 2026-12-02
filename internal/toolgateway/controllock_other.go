//go:build !unix

package toolgateway

import (
	"errors"
	"os"
)

func lockControl(_, owner string) (*os.File, error) {
	return nil, errors.New("the " + owner + "'s control socket needs a Unix system")
}
