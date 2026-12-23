package docker

import "github.com/Microsoft/go-winio"

func init() { dialPipe = winio.DialPipeContext }
