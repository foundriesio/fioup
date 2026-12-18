# Getting Started With Fioup

## Installing Fioup

### Dependencies
* `docker` >= 25.0.0 (`docker.io` package on Debian and Ubuntu, or `docker-ce` from Docker's own repository)
* `docker compose` >= 2.25.0 (`docker-compose` package on Debian, `docker-compose-v2` or `docker-compose-plugin` package on Ubuntu)

### Docker Image Store

Fioup supports two ways in which Docker stores images:

* The `overlay2` storage driver, which `docker.io` on Debian and Ubuntu uses.
* The containerd image store with the `overlayfs` snapshotter, which
  `docker-ce` 29 and newer uses on a fresh installation.

Run `docker info --format '{{.Driver}}'` to check: it prints `overlay2` or `overlayfs`.
The `fioup` service does not start with any other storage driver.

With the containerd image store, fioup installs app images straight into
Docker's containerd. It hard links the image layers from its app store,
so each layer is stored only once. This requires:

* Docker 29.5.2 or newer. Older versions fall back to `docker load`.
* The app store and containerd's root directory on the same file system.
  The app store is `pacman.reset_apps_root`, `/var/sota/reset-apps` by default,
  and containerd's root is `/var/lib/containerd` with `docker-ce`.
  If they are on different file systems, app installation fails.

### Official Debian Package (Recommended)

1. Update the `apt` package index and install packages needed to use the fioup `apt` repository:

   ```
   sudo apt update && sudo apt install -y apt-transport-https ca-certificates curl gnupg
   ```

1. Download the public signing key for the package repositories:

   ```
   curl -L https://fioup.foundries.io/pkg/deb/dists/stable/Release.gpg | sudo gpg --dearmor -o /etc/apt/trusted.gpg.d/fioup-stable.gpg
   ```

1. Add the appropriate `apt` repository.

   ```
   echo 'deb [signed-by=/etc/apt/trusted.gpg.d/fioup-stable.gpg] https://fioup.foundries.io/pkg/deb stable main' | sudo tee /etc/apt/sources.list.d/fioup.list
   ```

1. Install fioup

   ```
   sudo apt update && sudo apt install fioup
   ```

A systemd service, `fioup`, is created in a disabled state. This service
can optionally be enabled after [registering](./register-device.md) a device.

### Building From Source (Advanced)

> [!NOTE]
> These steps are described for a non-root user.

GitHub [releases](https://github.com/foundriesio/fioup/releases) hold the source code only.
Building it requires Go 1.26 or newer:

```
 git clone https://github.com/foundriesio/fioup
 cd fioup
 CGO_ENABLED=0 make build
```

This creates a statically compiled binary, `bin/fioup`.
The binary must be placed in the user's `PATH`. If the directory _is not_
writable by the user, then they must manually create a symlink:

```
 # Assuming /usr/local/bin/fioup
 sudo ln -s /usr/local/bin/fioup /usr/local/bin/docker-credential-fioup
```
