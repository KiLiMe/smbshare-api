module github.com/KiLiMe/smbshare-api

go 1.27.3

require (
	github.com/3xport/servesmb v1.0.2-0.20260628055724-7fe865e904fc
	github.com/hirochachacha/go-smb2 v1.1.0
	github.com/spf13/afero v1.15.0
	golang.org/x/sys v0.48.0
)

require (
	github.com/geoffgarside/ber v1.1.0 // indirect
	golang.org/x/crypto v0.42.0 // indirect
	golang.org/x/net v0.43.0 // indirect
	golang.org/x/text v0.29.0 // indirect
)

replace github.com/3xport/servesmb => github.com/KiLiMe/servesmb v1.0.3-smb1refuse.3
