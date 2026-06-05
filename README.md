# pcshare

Small Go CLI for uploading one file or a directory tree to pCloud and printing a public link.

## Setup

Create an OAuth app/token in pCloud and export the bearer token:

```sh
export PCLOUD_TOKEN="your-access-token"
```

The default API endpoint is `https://eapi.pcloud.com` for European accounts. Use `-region us` for `https://api.pcloud.com`, or override completely with `-api`.

## Usage

```sh
go run . ./file.pdf
go run . ./folder
go run . -remote /Inbox -region eu ./file.pdf
go run . -link-only ./file.pdf
```

By default files are uploaded below `/Shared`, and directory uploads create a timestamped folder such as `/Shared/photos-20260605-121314` before creating a public folder link. Existing file names are renamed by pCloud instead of overwritten unless `-rename-if-exists=false` is passed.

## Flags

```text
-token              pCloud OAuth bearer token, defaults to PCLOUD_TOKEN or PCLOUD_ACCESS_TOKEN
-region             eu or us, defaults to eu
-api                explicit API base URL
-remote             remote parent folder, defaults to /Shared
-rename-if-exists   ask pCloud to rename conflicts, defaults to true
-short              request a pc.cd short link, defaults to true
-link-only          print only the public link
-unique-dir         timestamp uploaded directory names, defaults to true
-timeout            HTTP timeout, defaults to 30m
```

The implementation uses pCloud's documented `createfolderifnotexists`, `uploadfile`, `getfilepublink`, and `getfolderpublink` HTTP/JSON methods.
