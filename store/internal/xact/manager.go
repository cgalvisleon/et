package xact

import (
	"slices"
	"sync"
	"time"

	"github.com/cgalvisleon/et/store/internal/page"
)

// running es una transacción en curso.
type running struct {
	done chan struct{} // la crea el primer Wait y se cierra en End: despierta a los que esperan (nil = nadie espera)
	xmin page.XID      // el Xmin de su snapshot, si tomó uno (0 = ninguno)
}

// maxFreeRunning es cuántas entradas running terminadas se guardan para reusar: Begin no asigna mientras la
// concurrencia no pase de ahí.
const maxFreeRunning = 256

// Transactions lleva las transacciones en curso: asigna xid, toma snapshots y hace esperar. La memoria crece solo
// con las transacciones en curso (la concurrencia), no con las que ya terminaron.
type Transactions struct {
	mu      sync.Mutex
	next    page.XID
	running map[page.XID]*running
	free    []*running // entradas de transacciones terminadas, para reusar en Begin (solo con mu tomado)

	// readers son los snapshots de solo lectura abiertos (TakeSnapshot), por número: su Xmin cuenta en OldestActive
	// hasta ReleaseSnapshot. Crece con los snapshots abiertos, no con las transacciones terminadas.
	readers    map[uint64]page.XID
	nextReader uint64
}

var _ Manager = (*Transactions)(nil)

// NewManager crea el registro de transacciones en curso, vacío.
// @param next: el siguiente xid a asignar (el nextXID de la recuperación); 0 empieza en 1.
func NewManager(next page.XID) *Transactions {
	return &Transactions{next: max(next, 1), running: map[page.XID]*running{}, readers: map[uint64]page.XID{}}
}

// Begin asigna el xid siguiente y anota la transacción en curso.
func (m *Transactions) Begin() page.XID {
	m.mu.Lock()
	defer m.mu.Unlock()
	xid := m.next
	m.next++
	var r *running
	if n := len(m.free); n > 0 {
		r, m.free = m.free[n-1], m.free[:n-1]
	} else {
		r = &running{}
	}
	m.running[xid] = r
	return xid
}

// End quita xid de las en curso y despierta a quien la espera. Se llama después de SetStatus.
func (m *Transactions) End(xid page.XID) {
	m.mu.Lock()
	r := m.running[xid]
	delete(m.running, xid)
	var done chan struct{}
	if r != nil {
		done = r.done
		*r = running{}
		if len(m.free) < maxFreeRunning {
			m.free = append(m.free, r)
		}
	}
	m.mu.Unlock()
	if done != nil {
		close(done)
	}
}

// Snapshot toma la foto actual para la transacción own (0 = solo lectura). El Xmin de la primera foto de own cuenta
// en OldestActive hasta su End.
func (m *Transactions) Snapshot(own page.XID) Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(own)
}

// snapshotLocked toma la foto con m.mu tomado.
func (m *Transactions) snapshotLocked(own page.XID) Snapshot {
	inProgress := make([]page.XID, 0, len(m.running))
	for xid := range m.running {
		inProgress = append(inProgress, xid)
	}
	slices.Sort(inProgress)

	xmin := m.next
	if len(inProgress) > 0 {
		xmin = inProgress[0]
	}
	if r := m.running[own]; r != nil && r.xmin == 0 {
		r.xmin = xmin
	}
	return Snapshot{Own: own, Xmin: xmin, Xmax: m.next, InProgress: inProgress}
}

// TakeSnapshot toma una foto de solo lectura (Own = 0) y la registra: su Xmin cuenta en OldestActive hasta
// ReleaseSnapshot con el número devuelto.
func (m *Transactions) TakeSnapshot() (Snapshot, uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := m.snapshotLocked(0)
	m.nextReader++
	m.readers[m.nextReader] = snap.Xmin
	return snap, m.nextReader
}

// ReleaseSnapshot quita del horizonte el snapshot de solo lectura id. Soltarlo dos veces no hace nada.
func (m *Transactions) ReleaseSnapshot(id uint64) {
	m.mu.Lock()
	delete(m.readers, id)
	m.mu.Unlock()
}

// Wait espera a que xid termine, hasta timeout (ErrWaitTimeout); timeout ≤ 0 espera sin límite. Una xid que no
// está en curso vuelve enseguida.
func (m *Transactions) Wait(xid page.XID, timeout time.Duration) error {
	m.mu.Lock()
	var done chan struct{}
	if r := m.running[xid]; r != nil {
		if r.done == nil {
			r.done = make(chan struct{})
		}
		done = r.done // la entrada se reusa tras End: fuera de mu solo se mira el canal
	}
	m.mu.Unlock()
	if done == nil {
		return nil
	}
	if timeout <= 0 {
		<-done
		return nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return ErrWaitTimeout
	}
}

// Advance sube el siguiente xid a asignar hasta next (nunca lo baja): la réplica lo usa con cada xid que ve en el
// WAL del primario, así su NextXID y el Xmax de sus snapshots cubren todo lo rehecho.
func (m *Transactions) Advance(next page.XID) {
	m.mu.Lock()
	m.next = max(m.next, next)
	m.mu.Unlock()
}

// NextXID es el siguiente xid a asignar.
func (m *Transactions) NextXID() page.XID {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.next
}

// OldestActive es el menor xid en curso, Xmin de un snapshot de una transacción en curso o Xmin de un snapshot de
// solo lectura abierto; NextXID si no hay.
func (m *Transactions) OldestActive() page.XID {
	m.mu.Lock()
	defer m.mu.Unlock()
	oldest := m.next
	for xid, r := range m.running {
		oldest = min(oldest, xid)
		if r.xmin != 0 {
			oldest = min(oldest, r.xmin)
		}
	}
	for _, xmin := range m.readers {
		oldest = min(oldest, xmin)
	}
	return oldest
}
