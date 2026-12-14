# Registering a Device

The registration command does several things:

* Creates a mTLS signing request for the backend: an update server or the
  FoundriesFactory™ Platform.
* Creates a device entry in the backend.
* Stores configuration and connection material under `/var/sota`.
* Ensures the Docker credential helper, `docker-credential-fioup`, is
  present. If not, it will try to symlink `fioup` -> `docker-credential-fioup`.
* Configure `$HOME/.docker/config.json` to use this helper for
  authenticating with `hub.foundries.io`.

## Registering With an Update Server

`fioup` registers a device with a self-hosted
[update server](https://github.com/foundriesio/update-server). Point the
`--device-api` and `--oauth-api` options at the server:

```
 sudo fioup register --factory <FACTORY_NAME> --name <NAME_FOR_DEVICE> \
   --device-api http://<SERVER>:8080/v1/devices \
   --oauth-api http://<SERVER>:8080/oauth2
```

The `DEVICE_API` and `OAUTH_BASE` environment variables set the same values
when the options are left out.

The command prints a user code and a link to the server's activation page.
Approve the code in the server's web UI, or with
`fiocli devices approve <user-code>`. The device then gets its client
certificate and a `/var/sota/sota.toml` that points to the server's Device
Gateway.

## Registering With the FoundriesFactory Platform

This section assumes you have created a Factory. Please follow
[sign up process](https://docs.foundries.io/latest/getting-started/signup/index.html)
if not.

To register a device run the following command:

```
 sudo fioup register --factory <FACTORY_NAME> --name <NAME_FOR_DEVICE>
```

### Example

```
 sudo fioup register --factory example-factory --name device-1
```

```
 Visit the link below in your browser to authorize this new device. This link will expire in 15 minutes.
  Device UUID: xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
  User code: xxxx-xxxx
  Browser URL: https://app.fioed.io/activate/

 Device is now registered. -
```

## Verifying Registration

The `check` subcommand can be used to verify connectivity with the
backend:

```
 $ sudo fioup check
```

On an update server, `fioup check` reports `target not found` until the
server has an update for the device's tag and hardware ID. The error names
the tag and hardware ID it looked for.

## Changing Apps That Run

The default behavior of `fioup` is to run all apps defined in a Target. This
can be overridden by setting the `pacman.compose_apps` field in
`/var/sota/sota.toml` to a comma separated list of applications. Examples
include:

```
[pacman]
# Run two apps, foo and bar
compose_apps = "foo,bar"

# Run no apps:
compose_apps = " "
```

Fioup parses and merges configuration options using the follow logic:

* `/usr/lib/sota/conf.d/*.toml`
* `/var/sota/sota.toml`
* `/etc/sota/conf.d/*.toml`

This provides the user a framework for overriding configuration options.
