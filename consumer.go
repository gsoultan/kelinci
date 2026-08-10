package kelinci

import (
	"fmt"
	"github.com/rabbitmq/amqp091-go"
	"time"
)

type Consumer interface {
	StartConsuming(queue string, d func(messages amqp091.Delivery))
	Connection() *Connection
	SetConnection(connection *Connection)
	Queue() string
	SetQueue(queue string)
	Consumer() string
	SetConsumer(consumer string)
	AutoAck() bool
	SetAutoAck(autoAck bool)
	Exclusive() bool
	SetExclusive(exclusive bool)
	NoLocal() bool
	SetNoLocal(noLocal bool)
	NoWait() bool
	SetNoWait(noWait bool)
	Args() amqp091.Table
	SetArgs(args amqp091.Table)
}

type consumer struct {
	connection *Connection
	queue      string
	consumer   string
	autoAck    bool
	exclusive  bool
	noLocal    bool
	noWait     bool
	args       amqp091.Table
}

func (c *consumer) Connection() *Connection {
	return c.connection
}

func (c *consumer) SetConnection(connection *Connection) {
	c.connection = connection
}

func (c *consumer) Queue() string {
	return c.queue
}

func (c *consumer) SetQueue(queue string) {
	c.queue = queue
}

func (c *consumer) Consumer() string {
	return c.consumer
}

func (c *consumer) SetConsumer(consumer string) {
	c.consumer = consumer
}

func (c *consumer) AutoAck() bool {
	return c.autoAck
}

func (c *consumer) SetAutoAck(autoAck bool) {
	c.autoAck = autoAck
}

func (c *consumer) Exclusive() bool {
	return c.exclusive
}

func (c *consumer) SetExclusive(exclusive bool) {
	c.exclusive = exclusive
}

func (c *consumer) NoLocal() bool {
	return c.noLocal
}

func (c *consumer) SetNoLocal(noLocal bool) {
	c.noLocal = noLocal
}

func (c *consumer) NoWait() bool {
	return c.noWait
}

func (c *consumer) SetNoWait(noWait bool) {
	c.noWait = noWait
}

func (c *consumer) Args() amqp091.Table {
	return c.args
}

func (c *consumer) SetArgs(args amqp091.Table) {
	c.args = args
}

// StartConsuming consumes queue until the process ends, redialling when the
// broker connection drops.
//
// It previously began with `<-c.connection.err`, which only ever receives when
// the connection closes — so on a healthy connection it blocked forever and
// never consumed. It worked at all only because Close closed that channel and
// a closed channel returns immediately, which is a coincidence rather than a
// design.
//
// Three further faults are fixed here. The channel error was discarded and then
// dereferenced, so a failed Channel() panicked. A failed Consume() fell through
// to range over a nil channel, blocking forever. And when the delivery channel
// closed — which is what a connection drop looks like — the function simply
// returned, so the consumer disappeared silently and the queue stopped draining
// with nothing logged.
func (c *consumer) StartConsuming(queue string, d func(messages amqp091.Delivery)) {
	c.queue = queue

	for {
		if !c.connection.IsConnected() {
			if err := c.connection.Reconnect(); err != nil {
				fmt.Println("kelinci: reconnect failed, queue:", queue, "err:", err)
				time.Sleep(ReconnectDelay)
				continue
			}
		}

		if !c.consumeOnce(queue, d) {
			time.Sleep(ReconnectDelay)
		}
	}
}

// consumeOnce attaches to queue and blocks until the delivery channel closes.
// Reports whether it managed to attach at all.
func (c *consumer) consumeOnce(queue string, d func(messages amqp091.Delivery)) bool {
	channel, err := c.connection.Channel()
	if err != nil {
		fmt.Println("kelinci: opening channel, queue:", queue, "err:", err)
		return false
	}
	defer func() { _ = channel.Close() }()

	messages, err := channel.Consume(c.queue, c.consumer, c.autoAck, c.exclusive, c.noLocal, c.noWait, c.args)
	if err != nil {
		fmt.Println("kelinci: consuming, queue:", queue, "err:", err)
		return false
	}

	c.handleMessages(messages, d)
	fmt.Println("kelinci: delivery channel closed, will redial, queue:", queue)
	return true
}

// handleMessages dispatches each delivery.
//
// One goroutine per delivery with no bound: a backlog becomes as many
// concurrent handlers as there are messages. Callers that care must bound it
// themselves — athena's router holds a process-wide semaphore.
func (c *consumer) handleMessages(messages <-chan amqp091.Delivery, d func(messages amqp091.Delivery)) {
	for m := range messages {
		go d(m)
	}
}

func NewConsumer(connection *Connection) Consumer {
	a := new(consumer)
	a.connection = connection
	return a
}
