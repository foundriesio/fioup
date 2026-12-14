# Remote Configuration

The FoundriesFactory™ Platform includes a feature for managing device configuration
remotely known as "[fioconfig](https://docs.foundries.io/latest/reference-manual/ota/configuring.html)".
Fioup has built-in support for this feature.

## Prerequisites

The device must be [registered](./register-device.md) with a Factory as
**root** to use remote configuration functions.

## Manual Usage

Fioup includes a few ways to work with configuration data.

### `config-check`

`sudo fioup config-check` makes a request to the [Device Gateway](https://docs.foundries.io/latest/reference-manual/ota/ota-architecture.html)
to check for new configuration data. If configuration has changed, it will
download and extract the data.

While the daemon is running, `config-check` fails with "another instance of
fioup is already running". The daemon checks for configuration on its own.

### `config-extract`

Devices often need access to configuration data in the boot process before
networking is available and the daemon might run. `sudo fioup config-extract` will
decrypt and extract the current copy of configuration data, `/var/sota/config.encrypted`,
to `/run/secrets` if its availble.

### `daemon mode`

By default, `sudo fioup daemon` checks with the Device Gateway for new configuration
data during each update interval. This can be disabled with `sudo fioup daemon --fioconfig=0`.

## Example

The most common use of fioconfig is configuring the list of apps a device
should run. This can be done in the web UI or with `fioctl` from your host
computer with:

```
 $ fioctl devices config updates <device> --apps comma,separated,list
```

## Remote Actions

Remote actions let an operator run a predefined command on a device and
get its output back. The command runs as the user that runs the fioup daemon,
`root` by default. Each action is an executable in
`/usr/share/fioconfig/actions`. The fioup package installs two of them,
`apt-update` and `reboot`. To add an action, install an executable there, for
example `/usr/share/fioconfig/actions/disk-usage`:

```
#!/bin/sh -e
df -h /
```

fioup reports the names of these executables to the Device Gateway only when
the list changes. It checks the list at its first check-in after it starts, so
restart the daemon after adding or removing an action:

```
 $ sudo systemctl restart fioup
```

When an operator triggers an action, the next check-in runs it through the
`fioconfig-oneshot` handler and uploads its output as a test result. A
check-in happens at each daemon interval, or right away with
`sudo fioup config-check`.

On a device registered with an
[update server](./register-device.md#registering-with-an-update-server),
trigger an action and read its output with `fiocli`:

```
 $ fiocli devices triggers list-configured <uuid>
 $ fiocli devices triggers run <uuid> disk-usage
 $ fiocli devices tests <uuid> <command-id> console.log
```

## Further Reading

 * Fioconfig [API, storage, and encryption details](https://docs.foundries.io/latest/reference-manual/ota/fioconfig.html)
 * [Example](https://docs.foundries.io/95/tutorials/configuring-and-sharing-volumes/dynamic-configuration-file.html) configuring a container
