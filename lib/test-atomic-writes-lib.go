// test-atomic-writes.go implements a multi-writer test and validates the data written
// to prove that atomic writes work as expected in append mode on a posix compliant OS.
// I.e. each write is complete and not interleved with parralel writes.

package lib

import (
	"os"
	"os/exec"
	"path/filepath"
	"fmt"
	"flag"
	"syscall"
)

func check(e error) {
    if e != nil {
        panic(e)
    }
}

func trunc_log(fd int, ln int) (err error){
	return syscall.Ftruncate(fd, int64(ln))
}

func map_log(fd int, length int) (d []byte, err error){
	var (
		off int64 = 0
		prot int = syscall.PROT_READ | syscall.PROT_WRITE
		flags int = syscall.MAP_SHARED
	)
	pgsz := int(syscall.Getpagesize())
	length = pgsz * ((length / pgsz) + 1)
	d, err = syscall.Mmap(fd, off, length, prot, flags)
	check(err)
	return
}

func map_log_readonly(fd int, length int) (d []byte, err error){
	var (
		off int64 = 0
		prot int = syscall.PROT_READ
		flags int = syscall.MAP_SHARED
	)
	pgsz := int(syscall.Getpagesize())
	length = pgsz * ((length / pgsz) + 1)
	d, err = syscall.Mmap(fd, off, length, prot, flags)
	return
}

// Open the file in append mode for sequential, atomic writing.
func open_file(path string) (fd int, err error) {
	fd, err = syscall.Open(path, syscall.O_RDONLY | syscall.O_APPEND, syscall.S_IREAD | syscall.S_IWRITE )
	return
}

// Create the file in append mode for sequential, atomic writing.
func open_or_create_file(path string) (fd int, err error) {
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		fmt.Printf("create directory %s, error: %v\n", dir, err)
		return -1, err
	}
	fd, err = syscall.Open(path, syscall.O_RDWR | syscall.O_CREAT | syscall.O_APPEND, syscall.S_IREAD | syscall.S_IWRITE )
	return
}

// Map the file's contents into memory begining at the 0 and extending for length.
func open_log(path string, length int) (fd int, d []byte, err error) {
	fd, _ = open_file(path)
	d, err = map_log(fd, length)
	if err != nil {
		fmt.Println("open_log: map failure ", err)
	}
	return
}

func append_msg(fd int, msg []byte) (nw int, err error){
	nw, err = syscall.Write(fd, msg)
	if err != nil {
		fmt.Printf("Write threw error: %s\n", err)
	}
	return // naked return
}

func Validate_bytes(path string, count int, size int, workers int) int {
	// Read all data as bytes and validate atomic write pattern expected.
	stat := syscall.Stat_t {}
	err := error(nil)
	fd := int(0)
	fd, err = open_file(path)
	if err == syscall.ENOENT {
		fmt.Printf("Validate_bytes: file=%s, file not found.\n", path)
		return 1
	}
	check(err)
	err = syscall.Fstat(fd, &stat)
	check(err)
	efs := count * size * workers
	emc := count * workers
	filesize := int(stat.Size)
	if filesize == 0 {
		fmt.Printf("Validate_bytes: file=%s, unexpected filesize=%d expected multiple of %d\n", path, filesize, efs)
		return 1
	}
	d, err := map_log_readonly(fd, int(filesize))
	check(err)
	lastByte := byte(d[0])
	lastMsg := lastByte
	msgSrcChangeCnt := 1
	msgCnt := 0
	errCnt := 0
	byteCount := 1
	if filesize % efs != 0 {
		errCnt++
		fmt.Printf("Validate_bytes: file=%s, unexpected filesize=%d expected multiple of %d\n", path, filesize, efs)
	}
	for i := 1 ; i < filesize ; i++ {
		if lastByte == d[i] {
			byteCount++
		} else if d[i] != '\n' {
			errCnt++
			fmt.Printf("Validate_bytes: file=%s, interleaved write: errCnt=%d byteCount=%d, size%d, msgSrcChangeCnt=%d\n", path, errCnt, byteCount, size, msgSrcChangeCnt)
		} else {
			i++
			msgCnt++
			byteCount++
			if byteCount != size {
				errCnt++
				fmt.Printf("Validate_bytes: file=%s, bad messages size: byteCount=%d, size=%d\n", path, byteCount, size)
			}
			if i == filesize { break }
			if lastMsg != d[i] {
				msgSrcChangeCnt++
				lastMsg = d[i]
			}
			byteCount = 1
		}
		lastByte = d[i]
		lastMsg = lastByte
	}
	if msgCnt % emc != 0 {
		fmt.Printf("Validate_bytes: file=%s, missed messages: msgCnt=%d expected multiple of %d\n", path, msgCnt, emc)
		errCnt++
	}
	fmt.Printf("Validate_bytes: file=%s, valid: source changes=%d, shuffle=%.2f, msgCnt=%d, errCnt=%d\n", path, msgSrcChangeCnt, float32(msgSrcChangeCnt)/float32(workers), msgCnt, errCnt)
	return (errCnt)
}

func close_log (fd int, file string){
	syscall.Close(fd)
}

func Write_bytes (count int, size int, workers int, worker int, filename string) {
	// As a worker append count messages unique to the worker.
	if worker > -1 {
		fd, err := open_or_create_file(filename)
		check(err)
		defer close_log(fd, filename)
		msg := make([]byte, size)
		for i := 0; i < size; i++ {
			msg[i] = byte('!' + worker)
		}
		msg[size-1] = '\n'
		for i := 0 ; i < count ; i++ {
			nw, err := append_msg(fd, []byte(msg))
			check(err)
			if nw != size {
				err = fmt.Errorf("bytes writen don't match len: %d <> %d", size, nw,)
				check(err)
			}
		}
	} else {
		err := error(nil)
		cmds := make([] *exec.Cmd, workers)
		os.Args = append(os.Args, []string{ "-worker", "0" } ...)
		// As the parent, start the workers with shared IO, wait for them, and test the results.
		for i:=0 ; i < workers ; i++ {
			workerNumber := fmt.Sprintf("%d", i)
			os.Args[len(os.Args) - 1] = workerNumber
			cmds[i] = exec.Command(os.Args[0], os.Args[1:]...)
			err = cmds[i].Start()
			fmt.Printf("started pid:%d err:%v\n", cmds[i].Process.Pid, err)
			check(err)
		}
		fmt.Printf("Each line of file %s will be %d bytes, written by %d workers, writing %d lines each.\n", filename, size, workers, count)
		// wait for each of them to finish
		for i:=0 ; i < workers ; i++ {
			err = cmds[i].Wait()
			fmt.Printf("Write_bytes: worker %d args: %s, returned error: %v\n", i, cmds[i].Args[0:], err)
		}
	}
}

type Cmdline_args struct {
	Count, Size, Workers, Worker int
	Readonly bool
	Filename string
}

// Handle comandline arguments. Main of this library needs to Init() or parse flags to handle the case
// where this process is a worker in the test.
func Parse_args(cl *Cmdline_args) {
    flag.StringVar(&cl.Filename, "f", "/tmp/testdata.txt", "f(ilename) to use for test")
    flag.IntVar(&cl.Count, "c", 50, "c(ount): of writes per worker, use at least 1")
    flag.IntVar(&cl.Size, "s", 1024, "s(size): in bytes to write, use at least 2")
    flag.IntVar(&cl.Workers, "w", 3, "w(orkers): number of concurent writers, use at least 1 and no more than 222")
    flag.BoolVar(&cl.Readonly, "readonly", false, "readonly: just run the validate function, use identical flags")
    flag.IntVar(&cl.Worker, "worker", -1, "worker: perform the writes, internal")
    flag.Parse()
    if cl.Workers > 222 || cl.Workers < 1 || cl.Count < 1 || cl.Size < 2 {
        fmt.Println("Option(s) of out bounds. Test using between 1 and 222 workers, writing at least 1 count each, of at least 2 bytes size.")
		flag.Usage()
        os.Exit(1) // This is fatal.
    }
    return
}
