package build_shared

import "strings"

func LinkerFlags(version string, debug bool) string {
	flags := []string{
		"-X github.com/sagernet/sing-box/constant.Version=" + version,
		"-X runtime.godebugDefault=multipathtcp=0,tlssha1=1",
		"-checklinkname=0",
	}
	if !debug {
		flags = append(flags, "-buildid=") //karing
	}
	return strings.Join(flags, " ")
}
