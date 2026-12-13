// Package compat produces connection strings and client snippets for Redis
// protocol clients, and probes a server for protocol parity (RESP3, ACL, TLS,
// cluster, modules). Snippets never contain a password: they read it from the
// CMO_PASSWORD environment variable.
package compat

import (
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Endpoint is how a client reaches one instance.
type Endpoint struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	TLS      bool   `json:"tls"`
	Username string `json:"username"`
	DB       int    `json:"db"`
}

// Snippet is a ready-to-paste example for one client library.
type Snippet struct {
	Client   string `json:"client"`
	Language string `json:"language"`
	Title    string `json:"title"`
	Install  string `json:"install,omitempty"`
	Code     string `json:"code"`
}

// PasswordEnv is where every snippet reads the password from.
const PasswordEnv = "CMO_PASSWORD"

func (e Endpoint) user() string {
	if e.Username == "" {
		return "default"
	}
	return e.Username
}

func (e Endpoint) addr() string { return net.JoinHostPort(e.Host, strconv.Itoa(e.Port)) }

// URL is the redis:// or rediss:// connection string with the password left
// as a placeholder.
func (e Endpoint) URL() string {
	scheme := "redis"
	if e.TLS {
		scheme = "rediss"
	}
	u := url.URL{Scheme: scheme, User: url.UserPassword(e.user(), "PASSWORD"), Host: e.addr()}
	if e.DB > 0 {
		u.Path = "/" + strconv.Itoa(e.DB)
	}
	return strings.Replace(u.String(), ":PASSWORD@", ":<password>@", 1)
}

func q(s string) string { return strconv.Quote(s) }

// Clients lists the supported snippet clients in display order.
var Clients = []string{"redis-cli", "valkey-cli", "ioredis", "redis-py", "go-redis", "lettuce", "jedis"}

// Snippets returns one snippet per client (or just the named one).
func Snippets(e Endpoint, only string) ([]Snippet, error) {
	if e.Host == "" || e.Port < 1 || e.Port > 65535 {
		return nil, fmt.Errorf("invalid endpoint %s:%d", e.Host, e.Port)
	}
	tlsCLI := ""
	if e.TLS {
		tlsCLI = " --tls"
	}
	db := ""
	if e.DB > 0 {
		db = fmt.Sprintf(" -n %d", e.DB)
	}
	all := map[string]Snippet{}
	for _, cli := range []string{"redis-cli", "valkey-cli"} {
		all[cli] = Snippet{Client: cli, Language: "shell", Title: cli + " (ACL user, password from the environment)",
			Code: fmt.Sprintf("REDISCLI_AUTH=\"$%s\" %s -h %s -p %d --user %s%s%s PING", PasswordEnv, cli, e.Host, e.Port, e.user(), tlsCLI, db)}
	}
	ioTLS := ""
	if e.TLS {
		ioTLS = fmt.Sprintf(",\n  tls: { servername: %s },", q(e.Host))
	}
	all["ioredis"] = Snippet{Client: "ioredis", Language: "javascript", Title: "Node.js (ioredis)", Install: "npm install ioredis",
		Code: fmt.Sprintf("import Redis from \"ioredis\";\n\nconst redis = new Redis({\n  host: %s,\n  port: %d,\n  username: %s,\n  password: process.env.%s,\n  db: %d%s\n});\n\nconsole.log(await redis.ping());\n",
			q(e.Host), e.Port, q(e.user()), PasswordEnv, e.DB, ioTLS)}
	pyTLS := "False"
	if e.TLS {
		pyTLS = "True"
	}
	all["redis-py"] = Snippet{Client: "redis-py", Language: "python", Title: "Python (redis-py)", Install: "pip install redis",
		Code: fmt.Sprintf("import os\nimport redis\n\nr = redis.Redis(\n    host=%s,\n    port=%d,\n    username=%s,\n    password=os.environ[%s],\n    db=%d,\n    ssl=%s,\n    protocol=3,\n)\nprint(r.ping())\n",
			q(e.Host), e.Port, q(e.user()), q(PasswordEnv), e.DB, pyTLS)}
	goTLS := ""
	goImport := ""
	if e.TLS {
		goTLS = fmt.Sprintf("\n\t\tTLSConfig: &tls.Config{ServerName: %s, MinVersion: tls.VersionTLS12},", q(e.Host))
		goImport = "\t\"crypto/tls\"\n"
	}
	all["go-redis"] = Snippet{Client: "go-redis", Language: "go", Title: "Go (go-redis)", Install: "go get github.com/redis/go-redis/v9",
		Code: fmt.Sprintf("package main\n\nimport (\n\t\"context\"\n%s\t\"fmt\"\n\t\"os\"\n\n\t\"github.com/redis/go-redis/v9\"\n)\n\nfunc main() {\n\trdb := redis.NewClient(&redis.Options{\n\t\tAddr:     %s,\n\t\tUsername: %s,\n\t\tPassword: os.Getenv(%s),\n\t\tDB:       %d,\n\t\tProtocol: 3,%s\n\t})\n\tfmt.Println(rdb.Ping(context.Background()).Result())\n}\n",
			goImport, q(e.addr()), q(e.user()), q(PasswordEnv), e.DB, goTLS)}
	lettuceTLS := ""
	if e.TLS {
		lettuceTLS = "\n    .withSsl(true)"
	}
	all["lettuce"] = Snippet{Client: "lettuce", Language: "java", Title: "Java (Lettuce)", Install: "io.lettuce:lettuce-core",
		Code: fmt.Sprintf("RedisURI uri = RedisURI.builder()\n    .withHost(%s)\n    .withPort(%d)\n    .withAuthentication(%s, System.getenv(%s).toCharArray())\n    .withDatabase(%d)%s\n    .build();\nRedisClient client = RedisClient.create(uri);\ntry (StatefulRedisConnection<String, String> conn = client.connect()) {\n    System.out.println(conn.sync().ping());\n}\n",
			q(e.Host), e.Port, q(e.user()), q(PasswordEnv), e.DB, lettuceTLS)}
	jedisTLS := "false"
	if e.TLS {
		jedisTLS = "true"
	}
	all["jedis"] = Snippet{Client: "jedis", Language: "java", Title: "Java (Jedis)", Install: "redis.clients:jedis",
		Code: fmt.Sprintf("JedisClientConfig config = DefaultJedisClientConfig.builder()\n    .user(%s)\n    .password(System.getenv(%s))\n    .database(%d)\n    .ssl(%s)\n    .build();\ntry (Jedis jedis = new Jedis(new HostAndPort(%s, %d), config)) {\n    System.out.println(jedis.ping());\n}\n",
			q(e.user()), q(PasswordEnv), e.DB, jedisTLS, q(e.Host), e.Port)}
	if only != "" {
		s, ok := all[only]
		if !ok {
			names := append([]string(nil), Clients...)
			sort.Strings(names)
			return nil, fmt.Errorf("unknown client %q (choose one of %s)", only, strings.Join(names, ", "))
		}
		return []Snippet{s}, nil
	}
	out := make([]Snippet, 0, len(Clients))
	for _, c := range Clients {
		out = append(out, all[c])
	}
	return out, nil
}
