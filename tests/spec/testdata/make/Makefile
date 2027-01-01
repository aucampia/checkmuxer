# Each integration method under GNU make, which names the check with $@
# through CHECKMUXER_NAME.
# .ONESHELL runs each recipe as one script, which the EXIT traps need.
SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c

export CHECKMUXER_NAME = $@

.PHONY: validate style tee fifo eval

validate:
	$(MAKE) -k style tee fifo eval

.ONESHELL:
style:
	checkmuxer run -- lint

tee:
	checkmuxer begin
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'rc=$$?
	trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
	checkmuxer end "$$rc" || [ "$$rc" -ge 129 ]
	case $$rc in 129|130|143) trap - HUP INT TERM; kill -$$((rc - 128)) $$$$ ;; esac' EXIT
	prepare 2>&1 | checkmuxer tee
	build 2>&1 | checkmuxer tee

fifo:
	checkmuxer begin --fifo
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'rc=$$?
	trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
	checkmuxer end "$$rc" || [ "$$rc" -ge 129 ]
	case $$rc in 129|130|143) trap - HUP INT TERM; kill -$$((rc - 128)) $$$$ ;; esac' EXIT
	prepare >>"$$(checkmuxer fifo stdout)" 2>>"$$(checkmuxer fifo stderr)"
	build >>"$$(checkmuxer fifo stdout)" 2>>"$$(checkmuxer fifo stderr)"

eval:
	eval "$$(checkmuxer begin --fifo --eval)"
	prepare
	build
