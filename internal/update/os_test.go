package update

import "runtime"

func runtimeIsDarwin() bool { return runtime.GOOS == "darwin" }
