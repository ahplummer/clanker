# Monitoring

A Grafana dashboard for clanker, and an alert for when its data stops arriving.

```
clanker -> systemd journal -> Telegraf at home pulls over SSH -> InfluxDB 2 -> Grafana
```

The home machine connects to the server, never the other way around, so the server needs no access to the home network. Telegraf's SSH key can only run `clanker-export`, which prints the last 24 hours of events. Influx overwrites repeated events, so pulls can overlap, and an outage of less than a day leaves no gap.

These files are set up for InfluxDB and Grafana running as [Umbrel](https://umbrel.com) apps. Elsewhere, change the Influx address in `telegraf.conf` and the Docker network below. The events are described in [Usage stats](../README.md#usage-stats).

| File | Purpose |
|---|---|
| `clanker-export` | Runs on the server and prints recent events |
| `Dockerfile`, `telegraf.conf` | The Telegraf container that pulls them |
| `setup.sh` | Creates the SSH key and `influx.env` |
| `dashboard.json` | The Grafana dashboard |

The text and sender names of messages sent over MCP are stored in Influx, so anyone who can log in to Grafana can read them. Nostr direct messages show a placeholder instead. `pull_key`, `influx.env` and `known_hosts` are created during setup. Do not commit them.

## Set up

### 1. InfluxDB

Create a bucket named `clanker`, a token that can only write to it, and a token that can only read it. The dashboard and the alert expect that bucket name.

### 2. Home machine

Copy this folder to `~/clanker-telegraf` on the home machine. There, run:

```sh
cd ~/clanker-telegraf
./setup.sh
```

It asks for the Influx organization, bucket and write token, then prints a public key for step 3.

Telegraf only connects to a server whose key it knows. On the server, print its key:

```sh
cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub
```

On the home machine, put it in `known_hosts`:

```sh
echo 'clanker.ahplummer.com <the line from the server>' > known_hosts
```

### 3. Server

Copy `clanker-export` to the server, then run this there, with the public key from step 2:

```sh
sudo install -m 755 clanker-export /usr/local/bin/clanker-export
sudo useradd --system --create-home --home-dir /var/lib/logpull --shell /bin/sh --groups systemd-journal logpull
sudo install -d -m 755 /var/lib/logpull/.ssh
echo 'restrict,command="/usr/local/bin/clanker-export" <public key>' | sudo tee /var/lib/logpull/.ssh/authorized_keys
sudo -u logpull /usr/local/bin/clanker-export
```

The last line should print a JSON list with at least one `inbox` event. The firewall must allow SSH from the home machine's public address.

### 4. Start Telegraf

On the home machine, in the same folder, build the image and test it once:

```sh
sudo docker build --pull -t clanker-telegraf .
sudo docker run --rm --network umbrel_main_network --env-file influx.env -v "$PWD":/config:ro clanker-telegraf telegraf --config /config/telegraf.conf --once
```

If there are no lines with `E!`, start it:

```sh
sudo docker run -d --name clanker-telegraf --restart unless-stopped --network umbrel_main_network --env-file influx.env -v "$PWD":/config:ro clanker-telegraf telegraf --config /config/telegraf.conf
```

It pulls every five minutes, on the clock. After a change to `telegraf.conf`, run `sudo docker restart clanker-telegraf`.

### 5. Grafana

1. Add an InfluxDB data source with the query language Flux, the URL `http://influxdb2_app_1:8086`, your organization, the bucket `clanker` and the read token.
2. Import `dashboard.json` and choose that data source. To update the dashboard later, import the file again and confirm the overwrite.

**Since last data** climbs to about 65 minutes and then resets, because clanker logs its inbox count every hour. Calls and messages do not reset it.

## Alert when data stops

This fires when clanker, the pull or Influx has stopped. It cannot fire if the machine running Grafana is down.

1. In Grafana, add a contact point of type Telegram, with the bot token and chat id from [Alerts](../README.md#alerts), and send a test.
2. Create an alert rule on the same data source, with this query:

   ```flux
   from(bucket: "clanker")
     |> range(start: -7d)
     |> filter(fn: (r) => r._measurement == "clanker" and r.event == "inbox" and r._field == "total")
     |> last()
     |> map(fn: (r) => ({_value: float(v: int(v: now()) - int(v: r._time)) / 1000000000.0}))
   ```

3. Fire when the last value is above `7800` seconds (130 minutes).
4. Create a folder and an evaluation group for the rule, both named `clanker`. Grafana needs them to save it. Evaluate the group every 5 minutes, with a pending period of 5 minutes.
5. Set the state for both no data and errors to Alerting, and choose the Telegram contact point.

## Alert when Nostr is disconnected

Only needed if you run [Nostr messages](../README.md#nostr-messages). Make a second rule like the one above, with this query:

```flux
from(bucket: "clanker")
  |> range(start: -130m)
  |> filter(fn: (r) => r._measurement == "clanker" and r.event == "nostr" and r._field == "relays")
  |> last()
  |> keep(columns: ["_value"])
```

Fire when the last value is below `1`, and set no data to Alerting. No data means that `clanker nostr` is not running.

## Problems

| Sign | Check |
|---|---|
| Every panel is empty | `sudo docker logs --since 15m clanker-telegraf` on the home machine, for lines with `E!` |
| The pull times out | The firewall may not allow the home machine's current public address |
| The pull works but events are missing | `sudo -u logpull /usr/local/bin/clanker-export` on the server |
