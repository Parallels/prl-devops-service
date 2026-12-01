package mappers

import (
	data_models "github.com/Parallels/prl-devops-service/data/models"
	"github.com/Parallels/prl-devops-service/models"
)

func MapDtoVirtualMachineSerialFromApi(m models.SerialPort) data_models.VirtualMachineSerial {
	mapped := data_models.VirtualMachineSerial{
		Enabled:    m.Enabled,
		Output:     m.Output,
		Socket:     m.Socket,
		SocketMode: m.SocketMode,
		State:      m.State,
	}

	return mapped
}

func MapDtoVirtualMachineSerialToApi(m data_models.VirtualMachineSerial) models.SerialPort {
	mapped := models.SerialPort{
		Enabled:    m.Enabled,
		Output:     m.Output,
		Socket:     m.Socket,
		SocketMode: m.SocketMode,
		State:      m.State,
	}

	return mapped
}
